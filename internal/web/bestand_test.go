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
	"media-watcher/internal/library"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/state"
)

func TestBestandTab(t *testing.T) {
	store, err := state.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Library.Enabled = true
	cfg.Library.MinRating = 6.5
	cfg.Library.ExcludeGenres = []string{"Horror"}
	cfg.Library.AllowGenres = []string{"Sci-Fi", "Crime"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	lib := library.New(library.Config{}, log) // nicht gestartet: DB "nicht bereit"
	h := New(cfg, "", store, nil, nil, nil, nil, logbuf.New(100), log, "test").WithLibrary(lib).Handler()

	code, body := get(t, h, "/?tab=bestand")
	if code != 200 {
		t.Fatalf("HTTP %d", code)
	}
	for _, want := range []string{">Bestand</a>", "MariaDB nicht erreichbar", "IMDb ≥ 6.5", "ohne Horror", "nur Sci-Fi, Crime", "neue Serien ab S01", "Plex ohne Quelle = BluRay"} {
		if !strings.Contains(body, want) {
			t.Errorf("fehlt: %q", want)
		}
	}
	// ohne Bestand kein Reiter
	h2 := testServer(t, nil)
	_, body = get(t, h2, "/?tab=bestand")
	if strings.Contains(body, ">Bestand</a>") {
		t.Error("Reiter ohne Bestand sichtbar")
	}
}

func TestBestandSettingsSpeichern(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	store, _ := state.Open(filepath.Join(dir, "state.json"))
	cfg := config.Default()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, cfgPath, store, nil, nil, nil, nil, logbuf.New(100), log, "test").Handler()
	form := url.Values{"t": {"bestand"}, "lib_enabled": {"1"}, "lib_host": {"192.168.1.10"}, "lib_port": {"3307"},
		"lib_user": {"mw"}, "lib_db": {"medien"}, "lib_minrating": {"6,5"}, "lib_minvotes": {"1000"},
		"lib_unrated": {"skip"}, "lib_genres": {"Horror, Reality-TV"}, "lib_allow": {"Sci-Fi, Thriller"}, "lib_serienliste": {"1"}, "lib_s01": {"1"}, "lib_unknown": {"web"},
		"lib_imdbhour": {"-1"}, "lib_plexhour": {"5"}, "lib_plexurl": {"http://plex:32400"},
		"conflict": {"skip"}, "workers": {"3"}, "encode_workers": {"2"}}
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
	l := c.Library
	if !l.Enabled || l.DB.Host != "192.168.1.10" || l.DB.Port != 3307 || l.DB.Name != "medien" || l.MinRating != 6.5 ||
		l.MinVotes != 1000 || l.Unrated != "skip" || strings.Join(l.ExcludeGenres, "|") != "Horror|Reality-TV" ||
		!l.SeriesFromS01 || !l.SeriesAllowOnly || strings.Join(l.AllowGenres, "|") != "Sci-Fi|Thriller" || l.UnknownSource != "web" || l.IMDbHour != -1 || l.PlexHour != 5 || l.PlexURL != "http://plex:32400" {
		t.Fatalf("%+v", l)
	}
}

func TestOhneVerarbeitung(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := config.Default()
	cfg.Process.Enabled = false
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store, _ := state.Open(filepath.Join(dir, "state.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, cfgPath, store, nil, nil, nil, nil, logbuf.New(100), log, "test").Handler()
	_, body := get(t, h, "/settings")
	if strings.Contains(body, `data-t="dest"`) || strings.Contains(body, "Untertitel") || !strings.Contains(body, `name="done_root"`) {
		t.Fatal("ohne Verarbeitung: Ziele/Untertitel ausblenden, Fertig-Ordner zeigen")
	}
	form := url.Values{"t": {"proc"}, "process_shown": {"1"}, "done_root": {"/media/fertig"}, "log_level": {"info"},
		"sec_count": {"1"}, "sec_0_remote": {"/TV-DE-720p"}, "sec_0_enabled": {"1"}, "sec_0_local": {""}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != 303 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	c, _ := config.LoadFile(cfgPath)
	if c.Process.Enabled || c.DoneRoot != "/media/fertig" || len(c.FTP.Sections) != 1 || c.FTP.Sections[0].Local != "TV-DE-720p" {
		t.Fatalf("%+v %q %+v", c.Process, c.DoneRoot, c.FTP.Sections)
	}
	if !c.Subs.ForcedOnly || !c.Classify.Enabled {
		t.Fatal("versteckte Felder der Verarbeitung dürfen nicht zurückgesetzt werden")
	}
}
