package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"media-watcher/internal/config"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/state"
)

func TestLogLevelUmschalten(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := config.Default()
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store, _ := state.Open(filepath.Join(dir, "state.json"))
	lv := new(slog.LevelVar)
	h := New(cfg, cfgPath, store, nil, nil, nil, nil, logbuf.New(100),
		slog.New(slog.NewTextHandler(io.Discard, nil)), "test").WithLogLevel(lv).Handler()

	_, body := get(t, h, "/log")
	if !strings.Contains(body, `<option value="info" selected>info</option>`) || !strings.Contains(body, "Aufbewahrung 3 Tage") {
		t.Fatal("Log-Seite zeigt Level/Aufbewahrung nicht")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/log/level", strings.NewReader(url.Values{"level": {"warn"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || lv.Level() != slog.LevelWarn {
		t.Fatalf("Level nicht umgeschaltet: code %d, level %v", rec.Code, lv.Level())
	}
	gespeichert, err := config.Load(cfgPath)
	if err != nil || gespeichert.LogLevel != "warn" {
		t.Fatalf("Level nicht gespeichert: %v %v", gespeichert.LogLevel, err)
	}
	ring := logbuf.New(10)
	ring.Write([]byte("time=2026-12-01T10:00:00Z level=INFO msg=x\n"))
	h2 := New(cfg, cfgPath, store, nil, nil, nil, nil, ring, slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Handler()
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, httptest.NewRequest("POST", "/log/clear", nil))
	if rec.Code != http.StatusSeeOther || len(ring.Lines(10, "")) != 0 {
		t.Fatal("Log löschen")
	}
	if ParseLevel("Warning") != slog.LevelWarn || ParseLevel("quatsch") != slog.LevelInfo || ParseLevel("debug") != slog.LevelDebug {
		t.Fatal("ParseLevel")
	}
}
