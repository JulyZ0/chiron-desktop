package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	maxFileRefBytes   = 64 * 1024
	maxRefDirEntries  = 100
	maxRefsPerMessage = 8
	maxRefsTotalBytes = 192 * 1024
)

func parseFileRefTokens(line string) []string {
	var out []string
	var seen map[string]struct{}
	for i := 0; i < len(line); i++ {
		if line[i] != '@' {
			continue
		}
		var b strings.Builder
		j := i + 1
		for j < len(line) {
			ch := line[j]
			if ch == '\\' && j+1 < len(line) && (line[j+1] == ' ' || line[j+1] == '\t') {
				b.WriteByte(line[j+1])
				j += 2
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' {
				break
			}
			if ch >= utf8.RuneSelf {
				r, size := utf8.DecodeRuneInString(line[j:])
				if isCJKPunct(r) {
					break
				}
				b.WriteString(line[j : j+size])
				j += size
				continue
			}
			b.WriteByte(ch)
			j++
		}
		i = j - 1
		tok := strings.TrimRightFunc(b.String(), isRefTrailingPunct)
		if tok == "" {
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, 4)
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}

func isRefTrailingPunct(r rune) bool {
	switch r {
	case '.', ',', ';', ':', '!', '?', ')', ']', '}':
		return true
	}
	return isCJKPunct(r)
}

func isCJKPunct(r rune) bool {
	switch r {
	case '。', '，', '、', '；', '：', '！', '？', '…', '（', '）', '「', '」', '《', '》':
		return true
	}
	return false
}

var sensitiveRefFiles = map[string]struct{}{
	".env":             {},
	".netrc":           {},
	".npmrc":           {},
	".pypirc":          {},
	".git-credentials": {},
	"id_rsa":           {},
	"id_dsa":           {},
	"id_ecdsa":         {},
	"id_ed25519":       {},
	"credentials":      {},
	"credentials.json": {},
}

var sensitiveRefSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks"}

var safeEnvTemplates = map[string]struct{}{
	".env.example":  {},
	".env.sample":   {},
	".env.template": {},
	".env.dist":     {},
}

func sensitiveRefReason(rel string) string {
	slash := filepath.ToSlash(rel)
	lower := strings.ToLower(slash)
	if lower == ".git" || strings.HasPrefix(lower, ".git/") {
		return "version-control internals"
	}
	base := path.Base(lower)
	if strings.HasPrefix(base, ".env") {
		if _, safe := safeEnvTemplates[base]; safe {
			return ""
		}
		if base == ".env" || strings.HasPrefix(base, ".env.") {
			return "may contain credentials"
		}
	}
	if _, hit := sensitiveRefFiles[base]; hit {
		return "may contain credentials"
	}
	for _, suf := range sensitiveRefSuffixes {
		if strings.HasSuffix(base, suf) {
			return "may contain credentials"
		}
	}
	return ""
}

func openRefFile(root, rel string) (*os.File, error) {
	if rootFS, err := os.OpenRoot(root); err == nil {
		defer rootFS.Close()
		return rootFS.Open(filepath.FromSlash(rel))
	}
	return os.Open(filepath.Join(root, filepath.FromSlash(rel)))
}

type refContent struct {
	text     string
	isDir    bool
	withheld string
}

func readRefContent(root, rel string) (refContent, error) {
	if reason := sensitiveRefReason(rel); reason != "" {
		return refContent{withheld: reason}, nil
	}
	abs, err := resolveProjectPath(root, rel)
	if err != nil {
		return refContent{}, err
	}
	info, statErr := os.Stat(abs)
	if statErr != nil {
		return refContent{}, statErr
	}
	if info.IsDir() {
		return refContent{text: listRefDirAt(abs), isDir: true}, nil
	}
	if !info.Mode().IsRegular() {
		return refContent{text: "[not a regular file — not inlined]"}, nil
	}
	f, openErr := openRefFile(root, rel)
	if openErr != nil {
		return refContent{}, openErr
	}
	defer f.Close()

	want := info.Size()
	if want > maxFileRefBytes {
		want = maxFileRefBytes
	}
	buf := make([]byte, want+1)
	n, readErr := io.ReadFull(f, buf)
	if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) && !errors.Is(readErr, io.EOF) {
		return refContent{}, readErr
	}
	data := buf[:n]
	truncated := n > maxFileRefBytes
	if truncated {
		data = data[:maxFileRefBytes]
	}
	return formatRefBytes(info.Size(), data, truncated), nil
}

func formatRefBytes(size int64, data []byte, truncated bool) refContent {
	if bytes.IndexByte(data[:min(len(data), binarySniffBytes)], 0) >= 0 {
		return refContent{text: fmt.Sprintf("[binary file, %d bytes — not inlined]", size)}
	}
	if truncated {
		for len(data) > 0 && !utf8.RuneStart(data[len(data)-1]) {
			data = data[:len(data)-1]
		}
	}
	if !utf8.Valid(data) {
		return refContent{text: fmt.Sprintf("[non-UTF-8 file, %d bytes — not inlined]", size)}
	}
	if truncated {
		return refContent{text: string(data) + fmt.Sprintf("\n…[truncated; file is %d bytes]…", size)}
	}
	return refContent{text: string(data)}
}

func listRefDirAt(abs string) string {
	dir, err := os.Open(abs)
	if err != nil {
		return "[directory not readable]"
	}
	defer dir.Close()

	names := make([]string, 0, maxRefDirEntries)
	scanned := 0
	scanCap := maxRefDirEntries * 20
	overflowed := false
	reason := ""
	for {
		batch, readErr := dir.ReadDir(dirBatchEntries)
		for _, e := range batch {
			scanned++
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if e.IsDir() {
				if isNoiseRefDir(name) {
					continue
				}
				names = append(names, name+"/")
			} else {
				names = append(names, name)
			}
			if len(names) >= scanCap {
				overflowed = true
				break
			}
		}
		if overflowed || readErr == io.EOF {
			break
		}
		if readErr != nil {
			reason = "[directory partially listed: read failed]"
			break
		}
	}
	sort.Strings(names)
	truncated := overflowed
	if len(names) > maxRefDirEntries {
		names = names[:maxRefDirEntries]
		truncated = true
	}
	return formatRefDirNames(names, truncated, reason)
}

func formatRefDirNames(names []string, truncated bool, reason string) string {
	var b strings.Builder
	b.Grow(len(names) * 24)
	b.WriteString(fmt.Sprintf("[directory listing, %d entries; file contents are not inlined — mention a listed path to read it]\n", len(names)))
	b.WriteString(strings.Join(names, "\n"))
	if truncated {
		b.WriteString("\n…[truncated; directory has more entries]…")
	}
	if reason != "" {
		b.WriteString("\n" + reason)
	}
	return b.String()
}

func isNoiseRefDir(name string) bool {
	switch name {
	case "node_modules", "dist", "build", "target", "__pycache__", "vendor", ".next", "coverage":
		return true
	}
	return false
}

var refTagPattern = regexp.MustCompile(`(?i)<(/?)(file|dir|refs-omitted)\b`)

func neutralizeRefTags(s string) string {
	if !strings.ContainsRune(s, '<') {
		return s
	}
	return refTagPattern.ReplaceAllString(s, "&lt;$1$2")
}

func buildFileRefBlock(root, rel string) (string, bool) {
	content, err := readRefContent(root, rel)
	if err != nil {
		return "", false
	}
	return wrapRefBlock(rel, content), true
}

func wrapRefBlock(rel string, content refContent) string {
	tag := "file"
	if content.isDir {
		tag = "dir"
	}
	var name bytes.Buffer
	_ = xml.EscapeText(&name, []byte(rel))

	body := neutralizeRefTags(content.text)

	var b strings.Builder
	b.Grow(len(body) + len(rel) + 48)
	b.WriteString("<" + tag + " path=\"" + name.String() + "\"")
	if content.withheld != "" {
		b.WriteString(" withheld=\"" + content.withheld + "\"")
	}
	b.WriteString(">\n")
	b.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("</" + tag + ">\n")
	return b.String()
}

func joinClientPath(root, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	for _, seg := range strings.Split(strings.ReplaceAll(rel, `\`, "/"), "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean("/" + strings.ReplaceAll(rel, `\`, "/"))
	cleaned = strings.TrimPrefix(cleaned, "/")
	sep := "/"
	if strings.Contains(root, `\`) {
		sep = `\`
	}
	root = strings.TrimRight(strings.TrimSpace(root), `/\`)
	if root == "" {
		return "", false
	}
	if cleaned == "" {
		return root, true
	}
	return root + sep + strings.ReplaceAll(cleaned, "/", sep), true
}

func buildClientFileRefBlock(ctx context.Context, claims *auth.Claims, loc projectLocator, rel string) (string, bool) {
	content, err := readClientRefContent(ctx, claims, loc, rel)
	if err != nil {
		slog.Warn("client file ref read failed", "project", loc.ID, "ref", rel, "error", err)
		return "", false
	}
	return wrapRefBlock(rel, content), true
}

func readClientRefContent(ctx context.Context, claims *auth.Claims, loc projectLocator, rel string) (refContent, error) {
	if reason := sensitiveRefReason(rel); reason != "" {
		return refContent{withheld: reason}, nil
	}
	abs, ok := joinClientPath(loc.RootPath, rel)
	if !ok {
		return refContent{}, errors.New("invalid ref path")
	}
	statResp, err := deviceHubSingleton.Call(ctx, smTenant(claims), claims.UserID, loc.DeviceID, deviceOpRequest{
		Op: "stat", Root: loc.RootPath, Path: abs,
	})
	if err != nil {
		return refContent{}, err
	}
	if statResp.Stat == nil {
		return refContent{}, errors.New("device returned no stat")
	}
	if statResp.Stat.IsDir {
		listResp, err := deviceHubSingleton.Call(ctx, smTenant(claims), claims.UserID, loc.DeviceID, deviceOpRequest{
			Op: "list", Root: loc.RootPath, Path: abs,
		})
		if err != nil {
			return refContent{}, err
		}
		names := make([]string, 0, len(listResp.Entries))
		for _, e := range listResp.Entries {
			name := e.Name
			if strings.HasPrefix(name, ".") {
				continue
			}
			if e.IsDir {
				if isNoiseRefDir(name) {
					continue
				}
				name += "/"
			}
			names = append(names, name)
		}
		sort.Strings(names)
		truncated := false
		if len(names) > maxRefDirEntries {
			names = names[:maxRefDirEntries]
			truncated = true
		}
		return refContent{text: formatRefDirNames(names, truncated, ""), isDir: true}, nil
	}
	mode := strings.ToLower(statResp.Stat.Mode)
	if mode != "" && !strings.Contains(mode, "regular") {
		return refContent{text: "[not a regular file — not inlined]"}, nil
	}
	readResp, err := deviceHubSingleton.Call(ctx, smTenant(claims), claims.UserID, loc.DeviceID, deviceOpRequest{
		Op: "read", Root: loc.RootPath, Path: abs, MaxBytes: maxFileRefBytes + 1,
	})
	if err != nil {
		return refContent{}, err
	}
	data, decErr := base64.StdEncoding.DecodeString(readResp.DataB64)
	if decErr != nil {
		return refContent{}, decErr
	}
	truncated := readResp.Truncated || len(data) > maxFileRefBytes
	if len(data) > maxFileRefBytes {
		data = data[:maxFileRefBytes]
	}
	return formatRefBytes(statResp.Stat.Size, data, truncated), nil
}

type projectLocator struct {
	ID       string
	Provider string
	DeviceID string
	RootPath string
	RootKey  string
}

func projectLocatorForSession(ctx context.Context, sessionID string) (projectLocator, bool) {
	if db.GlobalDBManager == nil || sessionID == "" {
		return projectLocator{}, false
	}
	claims := auth.GetClaims(ctx)
	if claims == nil {
		return projectLocator{}, false
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT w.id,
		        COALESCE(w.provider,'server') AS provider,
		        COALESCE(w.device_id,'') AS device_id,
		        COALESCE(w.root_path,'') AS root_path,
		        COALESCE(w.root_key,'') AS root_key
		   FROM session_map_nodes n
		   JOIN session_map_workspaces w ON w.id = n.workspace_id
		  WHERE n.session_id = $1 AND n.edge_kind = 'project'
		    AND w.tenant_id = $2 AND w.user_id = $3
		  LIMIT 1`, sessionID, smTenantID(claims), claims.UserID)
	if err != nil || row == nil {
		return projectLocator{}, false
	}
	loc := projectLocator{
		ID:       stringOf(row["id"]),
		Provider: stringOf(row["provider"]),
		DeviceID: stringOf(row["device_id"]),
		RootPath: stringOf(row["root_path"]),
		RootKey:  stringOf(row["root_key"]),
	}
	return loc, loc.ID != ""
}

func projectIDForSession(ctx context.Context, sessionID string) (string, bool) {
	loc, ok := projectLocatorForSession(ctx, sessionID)
	if !ok || loc.ID == "" {
		return "", false
	}
	return loc.ID, true
}

func projectRootFromLocator(claims *auth.Claims, loc projectLocator, ok bool) (string, bool) {
	if !ok || claims == nil || strings.TrimSpace(loc.RootPath) == "" {
		return "", false
	}
	if loc.Provider == smProviderClient {
		return loc.RootPath, true
	}
	if !projectRootAllowed(smTenant(claims), claims.UserID, claims.Role, loc.RootPath) {
		slog.Warn("project root outside user isolation; refs skipped",
			"user_id", claims.UserID, "root_path", loc.RootPath)
		return "", false
	}
	return loc.RootPath, true
}

func projectRootForSession(ctx context.Context, sessionID string) (string, bool) {
	claims := auth.GetClaims(ctx)
	if claims == nil {
		return "", false
	}
	loc, ok := projectLocatorForSession(ctx, sessionID)
	return projectRootFromLocator(claims, loc, ok)
}

func expandFileRefs(ctx context.Context, sessionID, text string) string {
	if text == "" || !strings.ContainsRune(text, '@') {
		return text
	}
	tokens := parseFileRefTokens(text)
	if len(tokens) == 0 {
		return text
	}
	claims := auth.GetClaims(ctx)
	if claims == nil {
		return text
	}
	loc, hasLoc := projectLocatorForSession(ctx, sessionID)
	if !hasLoc {
		return text
	}
	root, hasRoot := projectRootFromLocator(claims, loc, hasLoc)
	if !hasRoot {
		return text
	}
	if loc.Provider != smProviderClient && loc.ID != "" {
		if shadowRoot, err := activeShadowRoot(ctx, shadowPythonClient, loc.ID, root); err == nil && shadowRoot != "" {
			root = shadowRoot
		}
	}
	var body string
	if loc.Provider == smProviderClient {
		body = renderRefBlocksClient(ctx, claims, loc, tokens)
	} else {
		body = renderRefBlocks(ctx, root, tokens)
	}
	if body == "" {
		return text
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + "\n" + body
}

func renderRefBlocks(ctx context.Context, root string, tokens []string) string {
	return renderRefBlocksWith(ctx, tokens, func(tok string) (string, bool) {
		return buildFileRefBlock(root, tok)
	})
}

func renderRefBlocksClient(ctx context.Context, claims *auth.Claims, loc projectLocator, tokens []string) string {
	return renderRefBlocksWith(ctx, tokens, func(tok string) (string, bool) {
		return buildClientFileRefBlock(ctx, claims, loc, tok)
	})
}

func renderRefBlocksWith(ctx context.Context, tokens []string, build func(string) (string, bool)) string {
	var b strings.Builder
	b.Grow(4096)
	total := 0
	added := 0
	var omittedBytes []string
	omittedCount := 0
	var omittedSample []string
	for i, tok := range tokens {
		if ctx.Err() != nil {
			break
		}
		if added >= maxRefsPerMessage {
			omittedCount = len(tokens) - i
			for _, rest := range tokens[i:] {
				if len(omittedSample) >= maxOmittedListed {
					break
				}
				omittedSample = append(omittedSample, rest)
			}
			break
		}
		block, ok := build(tok)
		if !ok {
			continue
		}
		if added > 0 && total+len(block) > maxRefsTotalBytes {
			omittedBytes = append(omittedBytes, tok)
			continue
		}
		b.WriteString(block)
		total += len(block)
		added++
	}
	writeOmitted(&b, len(omittedBytes), omittedBytes,
		fmt.Sprintf("inline budget of %d bytes exceeded", maxRefsTotalBytes))
	writeOmitted(&b, omittedCount, omittedSample,
		fmt.Sprintf("more than %d refs in one message", maxRefsPerMessage))
	return b.String()
}

const maxOmittedListed = 32

func writeOmitted(b *strings.Builder, total int, listed []string, reason string) {
	if total == 0 || len(listed) == 0 {
		return
	}
	shown := listed
	if len(shown) > maxOmittedListed {
		shown = shown[:maxOmittedListed]
	}
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(strings.Join(shown, "\n")))
	b.WriteString(fmt.Sprintf("<refs-omitted count=\"%d\" reason=\"%s\">\n", total, reason))
	b.WriteString(escaped.String())
	if rest := total - len(shown); rest > 0 {
		b.WriteString(fmt.Sprintf("\n…and %d more not listed", rest))
	}
	b.WriteString("\n</refs-omitted>\n")
}
