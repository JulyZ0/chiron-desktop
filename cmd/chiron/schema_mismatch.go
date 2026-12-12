package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
)

const schemaMismatchFix = "schema 由 Go 侧 bootstrap 建立；确认 resources/migrations/sql 随包"

type schemaMismatch struct {
	Expected string   `json:"expected"`
	Actual   string   `json:"actual"`
	Reason   string   `json:"reason,omitempty"`
	Missing  []string `json:"missing_tables,omitempty"`
	Error    string   `json:"error,omitempty"`
}

const (
	schemaMismatchRevision      = "revision"
	schemaMismatchMissingTables = "missing_tables"
)

type schemaMismatchBody struct {
	Status   string   `json:"status"`
	Expected string   `json:"expected"`
	Actual   string   `json:"actual"`
	Reason   string   `json:"reason,omitempty"`
	Missing  []string `json:"missing_tables,omitempty"`
	Fix      string   `json:"fix"`
	Error    string   `json:"error,omitempty"`
}

func (m schemaMismatch) body() schemaMismatchBody {
	return schemaMismatchBody{
		Status:   "schema_mismatch",
		Expected: m.Expected,
		Actual:   m.Actual,
		Reason:   m.Reason,
		Missing:  m.Missing,
		Fix:      schemaMismatchFix,
		Error:    m.Error,
	}
}

func newSchemaMismatchHandler(m schemaMismatch) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeSchemaMismatchJSON(w, http.StatusMethodNotAllowed, m.body())
			return
		}
		writeSchemaMismatchJSON(w, http.StatusOK, m.body())
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body := m.body()
		body.Error = "gateway is unavailable: database schema does not match this build"
		writeSchemaMismatchJSON(w, http.StatusServiceUnavailable, body)
	})
	return mux
}

func writeSchemaMismatchJSON(w http.ResponseWriter, status int, body schemaMismatchBody) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Warn("schema mismatch response write failed", "error", err)
	}
}

func serveSchemaMismatchAndWait(cfg *config.Config, m schemaMismatch) {
	srv := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           newSchemaMismatchHandler(m),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(done)

	go func() {
		slog.Warn("serving schema-mismatch diagnostics only (no business routes)",
			"addr", srv.Addr, "expected", m.Expected, "actual", m.Actual, "reason", m.Reason)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("schema-mismatch server error", "error", err)
			done <- syscall.SIGQUIT
		}
	}()

	<-done
	slog.Info("shutting down schema-mismatch diagnostics")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Warn("schema-mismatch shutdown error", "error", err)
	}
}
