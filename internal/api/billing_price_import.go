package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	priceImportMaxRows  = 2000
	priceImportMaxBytes = 4 << 20
)

type priceImportSkip struct {
	Row    int    `json:"row"`
	Reason string `json:"reason"`
}

type rawPriceRow struct {
	Row       int
	Model     string
	Provider  string
	Currency  string
	InputRaw  string
	OutputRaw string
}

type priceImportRow struct {
	Model       string
	Provider    string
	Currency    string
	InputPer1K  float64
	OutputPer1K float64
}

type priceTx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type priceImportStore interface {
	ResolveProviders(ctx context.Context, models []string) map[string]string
	WithTx(ctx context.Context, fn func(tx priceTx) error) error
}

type dbPriceStore struct{}

func (dbPriceStore) ResolveProviders(ctx context.Context, models []string) map[string]string {
	out := make(map[string]string, len(models))
	if len(models) == 0 || db.GlobalDBManager == nil {
		return out
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT btrim(name)     AS model, btrim(provider) AS provider
		  FROM llm_models
		 WHERE name = ANY($1::text[])
		   AND provider IS NOT NULL AND btrim(provider) <> ''
		UNION ALL
		SELECT btrim(id)       AS model, btrim(provider) AS provider
		  FROM llm_models
		 WHERE id = ANY($1::text[])
		   AND provider IS NOT NULL AND btrim(provider) <> ''`, models)
	if err != nil {
		slog.Warn("model price import: provider resolve failed", "models", len(models), "error", err)
		return out
	}
	return collapseProviderMap(toModelProviderRows(rows))
}

func (dbPriceStore) WithTx(ctx context.Context, fn func(tx priceTx) error) error {
	if db.GlobalDBManager == nil {
		return errors.New("price store unavailable")
	}
	return db.GlobalDBManager.WithTransaction(ctx, func(tx pgx.Tx) error {
		return fn(pgxPriceTx{tx: tx})
	})
}

type pgxPriceTx struct{ tx pgx.Tx }

func (t pgxPriceTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.tx.Exec(ctx, sql, args...)
}

func ImportModelPrices(store priceImportStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}

		format, data, err := readPriceImportPayload(w, r)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}

		raw, skipped, err := parsePriceImport(format, data)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		if len(raw) > priceImportMaxRows {
			BadRequest(w, fmt.Sprintf("too many rows: %d (max %d)", len(raw), priceImportMaxRows))
			return
		}
		if store == nil {
			ServiceUnavailable(w, "price store unavailable")
			return
		}

		needProviders := make([]string, 0, 8)
		seen := make(map[string]bool, 8)
		for _, row := range raw {
			model := strings.TrimSpace(row.Model)
			if strings.TrimSpace(row.Provider) != "" || model == "" || seen[model] {
				continue
			}
			seen[model] = true
			needProviders = append(needProviders, model)
		}
		providers := store.ResolveProviders(r.Context(), needProviders)

		rows, validationSkips := validatePriceImportRows(raw, providers)
		skipped = append(skipped, validationSkips...)

		if len(rows) == 0 {
			OK(w, map[string]any{
				"imported":  0,
				"total":     len(raw),
				"skipped":   skipped,
				"format":    format,
				"effective": "next_call",
				"note":      "没有任何合法行，未写入数据库。",
			})
			return
		}

		err = store.WithTx(r.Context(), func(tx priceTx) error {
			for _, row := range rows {
				if _, execErr := tx.Exec(r.Context(), modelPriceUpsertSQL,
					row.Model, row.Provider, row.InputPer1K, row.OutputPer1K, row.Currency); execErr != nil {
					return execErr
				}
			}
			return nil
		})
		if err != nil {
			slog.Warn("model price import: transaction failed", "rows", len(rows),
				"user", claims.UserID, "error", err)
			ServiceUnavailable(w, "price import failed (rolled back); nothing was written")
			return
		}

		clearPriceCache()
		slog.Info("model price import: committed", "imported", len(rows),
			"skipped", len(skipped), "user", claims.UserID)

		OK(w, map[string]any{
			"imported":  len(rows),
			"total":     len(raw),
			"skipped":   skipped,
			"format":    format,
			"effective": "next_call",
			"note":      "新调用的成本立即按新单价折算；历史行 cost_cents 不回填，价格覆盖率立即生效。",
		})
	}
}

const modelPriceUpsertSQL = `
	INSERT INTO model_prices
	       (model, provider, input_per_1k, output_per_1k, currency,
	        sources, source_count, verified_at, updated_at)
	VALUES ($1, $2, $3, $4, $5, 'import', 1, now(), now())
	ON CONFLICT (model, provider) DO UPDATE
	   SET input_per_1k  = EXCLUDED.input_per_1k,
	       output_per_1k = EXCLUDED.output_per_1k,
	       currency      = EXCLUDED.currency,
	       sources       = EXCLUDED.sources,
	       source_count  = EXCLUDED.source_count,
	       verified_at   = now(),
	       updated_at    = now()`

func readPriceImportPayload(w http.ResponseWriter, r *http.Request) (string, []byte, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if strings.HasPrefix(mediaType, "multipart/") {
		return readMultipartPriceImport(w, r)
	}

	r.Body = http.MaxBytesReader(w, r.Body, priceImportMaxBytes)
	var body struct {
		Format string          `json:"format"`
		Data   json.RawMessage `json:"data"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		return "", nil, errors.New("invalid request body")
	}
	format := normalizePriceImportFormat(body.Format)
	if len(body.Data) == 0 {
		return "", nil, errors.New("data is required")
	}

	var asString string
	if err := json.Unmarshal(body.Data, &asString); err == nil {
		if format == "" {
			format = sniffPriceImportFormat([]byte(asString))
		}
		if format == "" {
			format = "csv"
		}
		return format, []byte(asString), nil
	}
	if format == "" {
		format = sniffPriceImportFormat(body.Data)
	}
	if format == "" {
		return "", nil, errors.New("format is required (csv|json)")
	}
	return format, body.Data, nil
}

func readMultipartPriceImport(w http.ResponseWriter, r *http.Request) (string, []byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, priceImportMaxBytes)
	if err := r.ParseMultipartForm(priceImportMaxBytes); err != nil {
		return "", nil, errors.New("invalid multipart form (or file larger than 4MB)")
	}
	format := normalizePriceImportFormat(r.FormValue("format"))

	file, header, err := r.FormFile("file")
	if err != nil {
		file, header, err = r.FormFile("data")
	}
	if err != nil {
		return "", nil, errors.New("file is required")
	}
	defer func() { _ = file.Close() }()

	if format == "" && header != nil {
		switch strings.ToLower(filepathExt(header.Filename)) {
		case ".json":
			format = "json"
		case ".csv", ".txt":
			format = "csv"
		}
	}
	raw, err := io.ReadAll(io.LimitReader(file, priceImportMaxBytes+1))
	if err != nil {
		return "", nil, errors.New("failed to read uploaded file")
	}
	if len(raw) > priceImportMaxBytes {
		return "", nil, errors.New("file larger than 4MB")
	}
	if format == "" {
		format = sniffPriceImportFormat(raw)
	}
	if format == "" {
		return "", nil, errors.New("format is required (csv|json)")
	}
	return format, raw, nil
}

func filepathExt(name string) string {
	if idx := strings.LastIndexByte(name, '.'); idx >= 0 {
		return name[idx:]
	}
	return ""
}

func normalizePriceImportFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "csv":
		return "csv"
	case "json":
		return "json"
	default:
		return ""
	}
}

func sniffPriceImportFormat(data []byte) string {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return ""
	}
	if trimmed[0] == '[' || trimmed[0] == '{' {
		return "json"
	}
	return "csv"
}

func parsePriceImport(format string, data []byte) ([]rawPriceRow, []priceImportSkip, error) {
	switch format {
	case "csv":
		return parsePriceCSV(data)
	case "json":
		return parsePriceJSON(data)
	default:
		return nil, nil, errors.New("format must be csv or json")
	}
}

var priceCSVRequiredColumns = []string{"model", "input_per_1k", "output_per_1k", "currency"}

func parsePriceCSV(data []byte) ([]rawPriceRow, []priceImportSkip, error) {
	data = stripBOM(data)
	reader := csv.NewReader(strings.NewReader(string(data)))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		return nil, nil, errors.New("csv is empty or has no header")
	}
	index := make(map[string]int, len(header))
	for i, name := range header {
		key := strings.ToLower(strings.TrimSpace(stripBOMString(name)))
		if key == "" {
			continue
		}
		if _, dup := index[key]; !dup {
			index[key] = i
		}
	}
	for _, required := range priceCSVRequiredColumns {
		if _, ok := index[required]; !ok {
			return nil, nil, fmt.Errorf("csv header missing column %q "+
				"(expected model,input_per_1k,output_per_1k,currency[,provider])", required)
		}
	}

	rows := make([]rawPriceRow, 0, 16)
	skipped := make([]priceImportSkip, 0)
	line := 1
	for {
		record, readErr := reader.Read()
		if errors.Is(readErr, io.EOF) {
			break
		}
		line++
		if readErr != nil {
			skipped = append(skipped, priceImportSkip{Row: line, Reason: "malformed csv row: " + readErr.Error()})
			continue
		}
		if isBlankRecord(record) {
			continue
		}
		if len(record) != len(header) {
			skipped = append(skipped, priceImportSkip{
				Row:    line,
				Reason: fmt.Sprintf("column count mismatch: got %d, want %d", len(record), len(header)),
			})
			continue
		}
		pick := func(key string) string {
			if idx, ok := index[key]; ok && idx < len(record) {
				return record[idx]
			}
			return ""
		}
		rows = append(rows, rawPriceRow{
			Row:       line,
			Model:     pick("model"),
			Provider:  pick("provider"),
			Currency:  pick("currency"),
			InputRaw:  pick("input_per_1k"),
			OutputRaw: pick("output_per_1k"),
		})
	}
	return rows, skipped, nil
}

type jsonPriceEntry struct {
	Model       string       `json:"model"`
	Provider    string       `json:"provider"`
	Currency    string       `json:"currency"`
	InputPer1K  *json.Number `json:"input_per_1k"`
	OutputPer1K *json.Number `json:"output_per_1k"`
}

func parsePriceJSON(data []byte) ([]rawPriceRow, []priceImportSkip, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(stripBOM(data)), "\xef\xbb\xbf"))
	if trimmed == "" {
		return nil, nil, errors.New("json is empty")
	}
	if strings.HasPrefix(trimmed, `"`) {
		var inner string
		if err := json.Unmarshal([]byte(trimmed), &inner); err != nil {
			return nil, nil, errors.New("invalid json string")
		}
		return parsePriceJSON([]byte(inner))
	}

	var entries []jsonPriceEntry
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
			return nil, nil, errors.New("invalid json array of price rows")
		}
	} else {
		var wrapper struct {
			Prices []jsonPriceEntry `json:"prices"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return nil, nil, errors.New("invalid json: expected an array or {\"prices\": [...]}")
		}
		if wrapper.Prices == nil {
			return nil, nil, errors.New("invalid json: expected an array or {\"prices\": [...]}")
		}
		entries = wrapper.Prices
	}

	rows := make([]rawPriceRow, 0, len(entries))
	for i, entry := range entries {
		row := rawPriceRow{
			Row:      i + 1,
			Model:    entry.Model,
			Provider: entry.Provider,
			Currency: entry.Currency,
		}
		if entry.InputPer1K != nil {
			row.InputRaw = entry.InputPer1K.String()
		}
		if entry.OutputPer1K != nil {
			row.OutputRaw = entry.OutputPer1K.String()
		}
		rows = append(rows, row)
	}
	return rows, nil, nil
}

func validatePriceImportRows(raw []rawPriceRow, providers map[string]string) ([]priceImportRow, []priceImportSkip) {
	rows := make([]priceImportRow, 0, len(raw))
	skipped := make([]priceImportSkip, 0)
	seen := make(map[string]int, len(raw))

	for _, item := range raw {
		model := strings.TrimSpace(item.Model)
		if model == "" {
			skipped = append(skipped, priceImportSkip{Row: item.Row, Reason: "model is required"})
			continue
		}
		if utf8.RuneCountInString(model) > modelPriceNameMax {
			skipped = append(skipped, priceImportSkip{
				Row: item.Row, Reason: fmt.Sprintf("model name too long (max %d)", modelPriceNameMax),
			})
			continue
		}

		input, ok := parsePriceNumber(item.InputRaw)
		if !ok {
			skipped = append(skipped, priceImportSkip{
				Row: item.Row, Reason: "input_per_1k must be a finite number >= 0",
			})
			continue
		}
		output, ok := parsePriceNumber(item.OutputRaw)
		if !ok {
			skipped = append(skipped, priceImportSkip{
				Row: item.Row, Reason: "output_per_1k must be a finite number >= 0",
			})
			continue
		}
		if input == 0 && output == 0 {
			skipped = append(skipped, priceImportSkip{
				Row: item.Row, Reason: "input_per_1k and output_per_1k cannot both be 0",
			})
			continue
		}

		currency := strings.ToUpper(strings.TrimSpace(item.Currency))
		if currency == "" {
			currency = "USD"
		}
		if currency != "USD" {
			skipped = append(skipped, priceImportSkip{Row: item.Row, Reason: "only USD is supported"})
			continue
		}

		provider := strings.TrimSpace(item.Provider)
		if provider == "" {
			provider = providers[model]
		}
		if utf8.RuneCountInString(provider) > modelPriceProviderMax {
			skipped = append(skipped, priceImportSkip{
				Row: item.Row, Reason: fmt.Sprintf("provider too long (max %d)", modelPriceProviderMax),
			})
			continue
		}

		key := model + "\x00" + provider
		if first, dup := seen[key]; dup {
			skipped = append(skipped, priceImportSkip{
				Row: item.Row, Reason: fmt.Sprintf("duplicate model/provider (first seen at row %d)", first),
			})
			continue
		}
		seen[key] = item.Row

		rows = append(rows, priceImportRow{
			Model:       model,
			Provider:    provider,
			Currency:    currency,
			InputPer1K:  input,
			OutputPer1K: output,
		})
	}
	return rows, skipped
}

func parsePriceNumber(raw string) (float64, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false
	}
	if !isFiniteNonNegative(value) {
		return 0, false
	}
	return value, true
}

func isBlankRecord(record []string) bool {
	for _, field := range record {
		if strings.TrimSpace(field) != "" {
			return false
		}
	}
	return true
}

func stripBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

func stripBOMString(s string) string {
	return strings.TrimPrefix(s, "\xef\xbb\xbf")
}
