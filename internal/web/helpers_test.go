package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"media-watcher/internal/config"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/state"
)

func testServer(t *testing.T, cfg *config.Config) http.Handler {
	store, err := state.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		cfg = config.Default()
	}
	return New(cfg, "", store, nil, nil, nil, nil, logbuf.New(100), slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Handler()
}

func get(t *testing.T, h http.Handler, ziel string) (int, string) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", ziel, nil))
	return rec.Code, rec.Body.String()
}
