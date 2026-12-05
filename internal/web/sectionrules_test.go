package web

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"media-watcher/internal/config"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/state"
)

func TestSectionRegelnAnzeige(t *testing.T) {
	cfg := config.Default()
	cfg.Library.Enabled = true
	cfg.Library.Sections = map[string]config.SectionRules{"Dokus": {Mode: config.RulesOwn, Kind: config.KindDocu, AllowGenres: []string{"Documentary"}}}
	h := testServer(t, cfg)
	_, body := get(t, h, "/settings")
	for _, want := range []string{"Regeln je Section", `value="Filme-4K"`, "automatisch = Film 4K (Profil)",
		`class="lr own"`, `value="Documentary"`, `name="lr_count" value="4"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	_, body = get(t, h, "/settings?t=sections&test="+url.QueryEscape("Planet.Erde.S03E04.German.DOKU.1080p.WEB.h264-GRP"))
	if !strings.Contains(body, "eigene Regeln · Doku") {
		t.Error("Filtertest zeigt die Section-Regeln nicht")
	}
}

func TestSectionRegelnSpeichern(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	store, _ := state.Open(filepath.Join(dir, "state.json"))
	h := New(config.Default(), cfgPath, store, nil, nil, nil, nil, logbuf.New(100), slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Handler()
	form := url.Values{"t": {"bestand"}, "conflict": {"skip"}, "workers": {"3"}, "encode_workers": {"2"},
		"lib_unrated": {"grab"}, "lib_unknown": {"bluray"}, "lib_minrating": {"6"},
		"sec_count":    {"2"},
		"sec_0_remote": {"/MOVIE-DE-1080p"}, "sec_0_local": {"Filme"}, "sec_0_enabled": {"1"},
		"sec_1_remote": {"/DOKU-DE-720p"}, "sec_1_local": {"Dokus"}, "sec_1_enabled": {"1"},
		"lr_count": {"3"},
		// Filme: global + auto -> wird nicht gespeichert
		"lr_0_name": {"Filme"}, "lr_0_mode": {"global"}, "lr_0_kind": {"auto"}, "lr_0_minrating": {"9"},
		// Dokus: eigene Regeln
		"lr_1_name": {"Dokus"}, "lr_1_mode": {"own"}, "lr_1_kind": {"docu"}, "lr_1_minrating": {"7,2"},
		"lr_1_minvotes": {"200"}, "lr_1_unrated": {"skip"}, "lr_1_allow": {"Documentary, History"}, "lr_1_s01": {"1"},
		// Filme-4K: global, aber Art erzwungen
		"lr_2_name": {"Filme-4K"}, "lr_2_mode": {"off"}, "lr_2_kind": {"movie4k"}, "lr_2_allow": {"Horror"}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != 303 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	c, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Library.Sections
	if _, ok := s["Filme"]; ok || len(s) != 2 {
		t.Fatalf("Sections: %+v", s)
	}
	d := s["Dokus"]
	if d.Mode != "own" || d.Kind != "docu" || d.MinRating != 7.2 || d.MinVotes != 200 || d.Unrated != "skip" ||
		strings.Join(d.AllowGenres, "|") != "Documentary|History" || !d.SeriesFromS01 || d.SeriesAllowOnly {
		t.Fatalf("Dokus: %+v", d)
	}
	k := s["Filme-4K"]
	if k.Mode != "off" || k.Kind != "movie4k" || len(k.AllowGenres) != 0 {
		t.Fatalf("Filme-4K: %+v", k)
	}
	if c.Library.MinRating != 6 {
		t.Fatalf("globale Regel verändert: %v", c.Library.MinRating)
	}
}
