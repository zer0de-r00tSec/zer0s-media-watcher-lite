// Package web stellt die Oberfläche bereit: Jobs, Retry, Logs, Konfiguration.
package web

import (
	"embed"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/fetch"
	"media-watcher/internal/irc"
	"media-watcher/internal/library"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/pipeline"
	"media-watcher/internal/state"
)

//go:embed templates/*.html
var tmplFS embed.FS

//go:embed static/icon.png
var iconPNG []byte

// Restarter übernimmt gespeicherte Einstellungen per internem Neustart.
type Restarter interface {
	Request(force bool)
	Pending() bool
	Busy() bool
}

type Server struct {
	cfg     *config.Config
	cfgPath string
	rs      Restarter
	store   *state.Store
	mgr     *pipeline.Manager
	dl      *fetch.Manager
	irc     *irc.Client
	lib     *library.Library // nil = Bestand aus
	lv      *slog.LevelVar   // aktuelles Log-Level (Auswahl auf der Log-Seite)
	logs    *logbuf.Ring
	log     *slog.Logger
	tmpl    *template.Template
	version string
}

// WithLogLevel gibt der Oberfläche das Log-Level, das sie zur Laufzeit umschalten darf.
func (s *Server) WithLogLevel(lv *slog.LevelVar) *Server {
	s.lv = lv
	return s
}

// ParseLevel: debug | info | warn | error -> slog.Level (unbekannt = info).
func ParseLevel(name string) slog.Level {
	switch config.NormLogLevel(name) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

func New(cfg *config.Config, cfgPath string, store *state.Store, mgr *pipeline.Manager, dl *fetch.Manager, ic *irc.Client, rs Restarter, logs *logbuf.Ring, log *slog.Logger, version string) *Server {
	funcs := template.FuncMap{
		// relname: Release-Name mit Umbruchstellen nach . _ - (statt mitten im Wort)
		"relname": func(n string) template.HTML {
			var b strings.Builder
			for _, r := range n {
				b.WriteString(template.HTMLEscapeString(string(r)))
				if r == '.' || r == '_' || r == '-' {
					b.WriteString("<wbr>")
				}
			}
			return template.HTML(b.String())
		},
		"ago": func(t time.Time) string {
			if t.IsZero() {
				return "–"
			}
			d := time.Since(t).Round(time.Second)
			switch {
			case d < time.Minute:
				return strconv.Itoa(int(d.Seconds())) + " s"
			case d < time.Hour:
				return strconv.Itoa(int(d.Minutes())) + " min"
			case d < 48*time.Hour:
				return strconv.Itoa(int(d.Hours())) + " h"
			}
			return t.Format("02.01.2006 15:04")
		},
		"dur": func(a, b time.Time) string {
			if a.IsZero() {
				return ""
			}
			if b.IsZero() || b.Before(a) {
				b = time.Now()
			}
			return b.Sub(a).Round(time.Second).String()
		},
		"q":    url.QueryEscape,
		"join": func(l []string) string { return strings.Join(l, "\n") },
		"add":  func(a, b int) int { return a + b },
		"list": func(v ...string) []string { return v },
		"size": func(b int64) string {
			switch {
			case b >= 1<<30:
				return strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64) + " GB"
			case b >= 1<<20:
				return strconv.FormatInt(b>>20, 10) + " MB"
			}
			return strconv.FormatInt(b>>10, 10) + " KB"
		},
	}
	t := template.Must(template.New("").Funcs(funcs).ParseFS(tmplFS, "templates/*.html"))
	return &Server{cfg: cfg, cfgPath: cfgPath, rs: rs, store: store, mgr: mgr, dl: dl, irc: ic, logs: logs, log: log, tmpl: t, version: version}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /log", s.logsPage)
	mux.HandleFunc("GET /settings", s.settingsPage)
	mux.HandleFunc("POST /settings", s.settingsSave)
	mux.HandleFunc("POST /settings/restart", s.settingsRestart)
	mux.HandleFunc("POST /telegram/test", s.telegramTest)
	mux.HandleFunc("POST /retry", s.retry)
	mux.HandleFunc("POST /forget", s.forget)
	mux.HandleFunc("POST /check", s.check)
	mux.HandleFunc("POST /log/level", s.logLevel)
	mux.HandleFunc("POST /log/clear", s.logClear)
	mux.HandleFunc("POST /bestand/sync", s.bestandSync)
	mux.HandleFunc("POST /bestand/follow", s.bestandFollow)
	mux.HandleFunc("POST /bestand/force", s.bestandForce)
	mux.HandleFunc("POST /bestand/clear", s.bestandClear)
	mux.HandleFunc("GET /api/jobs", s.apiJobs)
	for _, old := range []string{"/logs", "/downloads", "/config"} {
		target := map[string]string{"/logs": "/log", "/downloads": "/", "/config": "/settings"}[old]
		mux.Handle("GET "+old, http.RedirectHandler(target, http.StatusMovedPermanently))
	}
	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(iconPNG)
	})
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.loginSubmit)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return s.auth(mux)
}
