package notify

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"media-watcher/internal/config"
)

func TestTestnachricht(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.URL.Path != "/bot123:ABC/sendMessage" {
			t.Errorf("Pfad %s", r.URL.Path)
		}
		if r.FormValue("chat_id") == "falsch" {
			w.WriteHeader(400)
			io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
			return
		}
		got = r.FormValue("text")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	defer func() { apiBase = old }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	n := New(config.Telegram{Token: "123:ABC", ChatID: "42"}, log)
	if err := n.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Testnachricht") || !strings.Contains(got, "Fehler melden: aus") {
		t.Fatalf("Text: %q", got)
	}
	err := New(config.Telegram{Token: "123:ABC", ChatID: "falsch"}, log).Test(context.Background())
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("Fehlertext: %v", err)
	}
	if err := New(config.Telegram{}, log).Test(context.Background()); err == nil || !strings.Contains(err.Error(), "MW_TELEGRAM_TOKEN") {
		t.Fatalf("ohne Token: %v", err)
	}
	apiBase = "http://127.0.0.1:1"
	err = New(config.Telegram{Token: "123:ABC", ChatID: "42"}, log).Test(context.Background())
	if err == nil || strings.Contains(err.Error(), "123:ABC") {
		t.Fatalf("Token im Fehlertext: %v", err)
	}
}
