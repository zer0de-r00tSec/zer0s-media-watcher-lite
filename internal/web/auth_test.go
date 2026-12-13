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

func authHandler(t *testing.T, login bool, pass string) http.Handler {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Web.Login, cfg.Web.Password = login, pass
	store, _ := state.Open(filepath.Join(dir, "state.json"))
	return New(cfg, filepath.Join(dir, "config.json"), store, nil, nil, nil, nil, logbuf.New(10),
		slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Handler()
}

func do(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLoginStandardAus(t *testing.T) {
	// Standard: kein Login – auch wenn ein Passwort gesetzt ist.
	for _, pass := range []string{"", "geheim"} {
		rec := do(authHandler(t, false, pass), httptest.NewRequest("GET", "/log", nil))
		if rec.Code != http.StatusOK || rec.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("pass %q: erwartet offen, code %d", pass, rec.Code)
		}
	}
	if rec := do(authHandler(t, false, ""), httptest.NewRequest("GET", "/settings", nil)); !strings.Contains(rec.Body.String(), `name="web_login"`) {
		t.Fatal("Schalter „Login verlangen“ fehlt in den Einstellungen")
	}
	// Login an, aber kein Passwort: bleibt offen.
	if rec := do(authHandler(t, true, ""), httptest.NewRequest("GET", "/log", nil)); rec.Code != http.StatusOK {
		t.Fatalf("Login ohne Passwort sollte offen bleiben, code %d", rec.Code)
	}
}

func TestLoginAn(t *testing.T) {
	h := authHandler(t, true, "geheim")

	rec := do(h, httptest.NewRequest("GET", "/log", nil))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=%2Flog") {
		t.Fatalf("erwartet Weiterleitung zur Anmeldung, code %d loc %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Header().Get("WWW-Authenticate") != "" {
		t.Fatal("kein Basic-Auth-Popup mehr")
	}
	if rec := do(h, httptest.NewRequest("GET", "/login", nil)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Anmelden") {
		t.Fatalf("Anmeldeseite fehlt, code %d", rec.Code)
	}
	if rec := do(h, httptest.NewRequest("GET", "/healthz", nil)); rec.Code != http.StatusOK {
		t.Fatal("healthz muss offen bleiben")
	}
	if rec := do(h, httptest.NewRequest("GET", "/api/jobs", nil)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("API ohne Anmeldung: code %d", rec.Code)
	}

	post := func(user, pass, next string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"user": {user}, "password": {pass}, "next": {next}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return do(h, req)
	}
	if rec := post("admin", "falsch", "/log"); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("falsches Passwort angenommen, code %d", rec.Code)
	}
	if rec := post("admin", "geheim", "//evil.example"); rec.Header().Get("Location") != "/" {
		t.Fatalf("fremdes Ziel nicht abgefangen: %q", rec.Header().Get("Location"))
	}
	rec = post("admin", "geheim", "/log")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/log" {
		t.Fatalf("Anmeldung fehlgeschlagen, code %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly {
		t.Fatal("Sitzungs-Cookie fehlt")
	}
	req := httptest.NewRequest("GET", "/log", nil)
	req.AddCookie(cookies[0])
	if rec := do(h, req); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Abmelden") {
		t.Fatalf("mit Sitzung kein Zugriff, code %d", rec.Code)
	}
	// manipuliertes Cookie
	bad := *cookies[0]
	bad.Value = "9999999999." + strings.Repeat("0", 64)
	req = httptest.NewRequest("GET", "/log", nil)
	req.AddCookie(&bad)
	if rec := do(h, req); rec.Code != http.StatusSeeOther {
		t.Fatal("gefälschtes Cookie angenommen")
	}
	// Skripte: Basic-Auth weiterhin möglich
	req = httptest.NewRequest("GET", "/api/jobs", nil)
	req.SetBasicAuth("admin", "geheim")
	if rec := do(h, req); rec.Code != http.StatusOK {
		t.Fatalf("Basic-Auth für Skripte: code %d", rec.Code)
	}
	// anderes Passwort = alte Sitzung ungültig
	h2 := authHandler(t, true, "neu")
	req = httptest.NewRequest("GET", "/log", nil)
	req.AddCookie(cookies[0])
	if rec := do(h2, req); rec.Code != http.StatusSeeOther {
		t.Fatal("Sitzung überlebt Passwortwechsel")
	}
}
