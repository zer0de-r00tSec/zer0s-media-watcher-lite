package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"media-watcher/internal/library"
)

// WithLibrary hängt den Bestand an (nil = Reiter „Bestand“ aus).
func (s *Server) WithLibrary(l *library.Library) *Server {
	s.lib = l
	return s
}

type bestandView struct {
	St        library.Status
	Ready     bool
	Rules     string
	Plex      bool
	ListOnly  bool
	Filter    string
	Q         string
	Decisions []library.Decision
	Follows   []library.Follow
	Err       string
}

func (s *Server) bestandData(r *http.Request) *bestandView {
	v := &bestandView{St: s.lib.Status(), Ready: s.lib.Ready(), Filter: r.URL.Query().Get("bf"),
		Q: strings.TrimSpace(r.URL.Query().Get("bq")), Plex: s.cfg.Library.PlexURL != "" && s.cfg.Library.PlexToken != "",
		ListOnly: s.cfg.Library.SeriesAllowOnly}
	l := s.cfg.Library
	var rules []string
	if l.MinRating > 0 {
		rules = append(rules, "IMDb ≥ "+formatFloat(l.MinRating))
	}
	if l.MinVotes > 0 {
		rules = append(rules, "≥ "+formatInt(int64(l.MinVotes))+" Stimmen")
	}
	if len(l.AllowGenres) > 0 {
		rules = append(rules, "nur "+strings.Join(l.AllowGenres, ", "))
	}
	if len(l.ExcludeGenres) > 0 {
		rules = append(rules, "ohne "+strings.Join(l.ExcludeGenres, ", "))
	}
	if l.SeriesAllowOnly {
		rules = append(rules, "Serien nur von der Liste")
	} else if l.SeriesFromS01 {
		rules = append(rules, "neue Serien ab S01")
	}
	rules = append(rules, "Plex ohne Quelle = "+map[string]string{"bluray": "BluRay", "web": "WEB"}[l.UnknownSource])
	v.Rules = strings.Join(rules, " · ")
	if !v.Ready {
		return v
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var err error
	if v.Decisions, err = s.lib.Recent(ctx, v.Filter, v.Q, 200); err != nil {
		v.Err = err.Error()
	}
	if v.Follows, err = s.lib.Follows(ctx); err != nil && v.Err == "" {
		v.Err = err.Error()
	}
	return v
}

func (s *Server) bestandBack(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/?tab=bestand&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) bestandSync(w http.ResponseWriter, r *http.Request) {
	if s.lib == nil {
		http.NotFound(w, r)
		return
	}
	switch r.FormValue("was") {
	case "imdb":
		s.lib.TriggerIMDb()
		s.bestandBack(w, r, "IMDb-Import gestartet – dauert einige Minuten.")
	case "plex":
		s.lib.TriggerPlex()
		s.bestandBack(w, r, "Plex-Abgleich gestartet.")
	default:
		s.bestandBack(w, r, "")
	}
}

func (s *Server) bestandFollow(w http.ResponseWriter, r *http.Request) {
	if s.lib == nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if r.FormValue("plex") == "1" {
		n, err := s.lib.FollowFromPlex(ctx)
		if err != nil {
			s.bestandBack(w, r, "Fehler: "+err.Error())
			return
		}
		s.bestandBack(w, r, formatInt(int64(n))+" Serien aus Plex übernommen.")
		return
	}
	if norm := r.FormValue("weg"); norm != "" {
		if err := s.lib.Unfollow(ctx, norm); err != nil {
			s.bestandBack(w, r, "Fehler: "+err.Error())
			return
		}
		s.bestandBack(w, r, "Serie wird nicht mehr verfolgt.")
		return
	}
	title := strings.TrimSpace(r.FormValue("titel"))
	tt := strings.ToLower(strings.TrimSpace(r.FormValue("imdb")))
	if title == "" {
		s.bestandBack(w, r, "Titel fehlt.")
		return
	}
	if err := s.lib.Follow(ctx, "", tt, title); err != nil {
		s.bestandBack(w, r, "Fehler: "+err.Error())
		return
	}
	s.bestandBack(w, r, title+" wird verfolgt – alle Staffeln werden geladen.")
}
