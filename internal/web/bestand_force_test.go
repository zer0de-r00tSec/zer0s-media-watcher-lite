package web

import (
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"media-watcher/internal/config"
	"media-watcher/internal/library"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/state"
)

func TestMissingGenres(t *testing.T) {
	if g := missingGenres(nil, "Comedy,Drama"); g != nil {
		t.Fatalf("leere Liste = alles erlaubt, nichts hinzufügen: %v", g)
	}
	if g := missingGenres([]string{"drama", "Sci-Fi"}, "Comedy, Drama"); !reflect.DeepEqual(g, []string{"Comedy"}) {
		t.Fatalf("got %v", g)
	}
}

func TestAddAllowGenres(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := config.Default()
	cfg.Library.AllowGenres = []string{"Drama"}
	cfg.Library.Sections = map[string]config.SectionRules{"Dokus": {Mode: config.RulesOwn, AllowGenres: []string{"Documentary"}}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	store, _ := state.Open(filepath.Join(dir, "state.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, path, store, nil, nil, nil, nil, logbuf.New(10), log, "test")
	if m, err := s.addAllowGenres("Filme", "Comedy,Drama"); err != nil || !strings.Contains(m, "global") {
		t.Fatalf("%q %v", m, err)
	}
	if m, err := s.addAllowGenres("Dokus", "Comedy"); err != nil || !strings.Contains(m, "Section Dokus") {
		t.Fatalf("%q %v", m, err)
	}
	nc, _ := config.LoadFile(path)
	if !reflect.DeepEqual(nc.Library.AllowGenres, []string{"Drama", "Comedy"}) {
		t.Fatalf("global: %v", nc.Library.AllowGenres)
	}
	if !reflect.DeepEqual(nc.Library.Sections["Dokus"].AllowGenres, []string{"Documentary", "Comedy"}) {
		t.Fatalf("Dokus: %v", nc.Library.Sections["Dokus"].AllowGenres)
	}
}

func TestBestandZeilenUndSeiten(t *testing.T) {
	store, _ := state.Open(filepath.Join(t.TempDir(), "state.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(config.Default(), "", store, nil, nil, nil, nil, logbuf.New(10), log, "test")
	v := &bestandView{Ready: true, CanForce: true, Page: 2, PrevPage: 1, NextPage: 3, Filter: "skip", Q: "gem",
		Decisions: []decRow{{Decision: library.Decision{Name: "Some.Show.S01E07.German.DL.720p.WebHD.H264-GRP",
			Section: "Dokus", Action: "skip", Status: "skipped", Series: true, Season: 1, Episode: 7}, AddGenres: "Comedy"},
			{Decision: library.Decision{Name: "Film.2025.German.1080p.BluRay.x264-X", Action: "grab", Status: "done"}}}}
	var b strings.Builder
	if err := s.tmpl.ExecuteTemplate(&b, "rows", map[string]any{"Tab": "bestand", "B": v}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{`class="force"`, `data-series="1"`, `data-season="1"`, `data-episode="7"`, `data-genres="Comedy"`,
		"Liste leeren", "bp=3", "Seite 2", `<td class="tact">`, "Show.<wbr>S01E07"} {
		if !strings.Contains(out, want) {
			t.Errorf("fehlt %q", want)
		}
	}
	if strings.Count(out, `class="force"`) != 1 {
		t.Error("trotzdem laden nur bei übersprungenen Einträgen")
	}
}

func TestSerienListeSeiten(t *testing.T) {
	store, _ := state.Open(filepath.Join(t.TempDir(), "state.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(config.Default(), "", store, nil, nil, nil, nil, logbuf.New(10), log, "test")
	var fs []library.Follow
	for i := 0; i < 45; i++ {
		fs = append(fs, library.Follow{Norm: "s" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Title: "Serie " + string(rune('A'+i%26)) + string(rune('a'+i/26))})
	}
	v := &bestandView{Ready: true, Page: 1, FPage: 2, FPages: 3, FPrev: 1, FNext: 3, FTotal: 45, Follows: fs[20:40], Filter: "skip"}
	var b strings.Builder
	if err := s.tmpl.ExecuteTemplate(&b, "rows", map[string]any{"Tab": "bestand", "B": v}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"<b>2</b>", "fp=3", "45 Serien", "bf=skip"} {
		if !strings.Contains(out, want) {
			t.Errorf("fehlt %q", want)
		}
	}
	if u := v.DecURL(2); !strings.Contains(u, "fp=2") || !strings.Contains(u, "bp=2") {
		t.Errorf("DecURL behält Serien-Seite nicht: %s", u)
	}
}
