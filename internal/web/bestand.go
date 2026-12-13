package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"media-watcher/internal/config"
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
	Decisions []decRow
	Follows   []library.Follow
	Err       string
	// Seiten (20 Einträge je Seite)
	Page, PrevPage, NextPage int
	// Serien-Liste: Suche über alle Einträge, 20 je Seite
	FQ                          string
	FPage, FPrev, FNext, FPages int
	FTotal                      int
	Back                        string // Filter/Suche/Seite für die Rückkehr nach einer Aktion
	CanForce                    bool   // „trotzdem laden“ möglich (FTP an, kein Dry-Run)
}

// decRow: Entscheidung plus das, was „trotzdem laden“ anbieten kann.
type decRow struct {
	library.Decision
	AddGenres string // Genres, die der Erlaubt-Liste der Section fehlen (leer = Liste aus oder nichts fehlt)
}

const bestandPageSize = 20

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
	v.Page = 1
	if p, err := strconv.Atoi(r.URL.Query().Get("bp")); err == nil && p > 1 {
		v.Page = p
	}
	back := url.Values{}
	for _, k := range []string{"bf", "bq", "bp", "fq", "fp"} {
		if x := r.URL.Query().Get(k); x != "" {
			back.Set(k, x)
		}
	}
	v.Back = back.Encode()
	v.CanForce = s.dl != nil && !s.cfg.DryRun
	decs, err := s.lib.Recent(ctx, v.Filter, v.Q, bestandPageSize+1, (v.Page-1)*bestandPageSize)
	if err != nil {
		v.Err = err.Error()
	}
	if len(decs) > bestandPageSize {
		decs, v.NextPage = decs[:bestandPageSize], v.Page+1
	}
	if v.Page > 1 {
		v.PrevPage = v.Page - 1
	}
	for _, d := range decs {
		row := decRow{Decision: d}
		if d.Action == "skip" {
			row.AddGenres = strings.Join(missingGenres(s.cfg.Library.RulesFor(d.Section).AllowGenres, d.Genres), ", ")
		}
		v.Decisions = append(v.Decisions, row)
	}
	follows, err := s.lib.Follows(ctx)
	if err != nil && v.Err == "" {
		v.Err = err.Error()
	}
	v.FQ = strings.TrimSpace(r.URL.Query().Get("fq"))
	if v.FQ != "" {
		q := strings.ToLower(v.FQ)
		var hit []library.Follow
		for _, f := range follows {
			if strings.Contains(strings.ToLower(f.Title), q) || strings.EqualFold(f.TConst, v.FQ) {
				hit = append(hit, f)
			}
		}
		follows = hit
	}
	v.FTotal = len(follows)
	v.FPages = (len(follows) + bestandPageSize - 1) / bestandPageSize
	v.FPage = 1
	if p, err := strconv.Atoi(r.URL.Query().Get("fp")); err == nil && p > 1 {
		v.FPage = p
	}
	if v.FPages > 0 && v.FPage > v.FPages {
		v.FPage = v.FPages
	}
	if from := (v.FPage - 1) * bestandPageSize; from < len(follows) {
		to := min(from+bestandPageSize, len(follows))
		v.Follows = follows[from:to]
	}
	if v.FPage > 1 {
		v.FPrev = v.FPage - 1
	}
	if v.FPage < v.FPages {
		v.FNext = v.FPage + 1
	}
	return v
}

func (s *Server) bestandBack(w http.ResponseWriter, r *http.Request, msg string) {
	q, _ := url.ParseQuery(r.FormValue("back"))
	q.Set("tab", "bestand")
	q.Set("msg", msg)
	http.Redirect(w, r, "/?"+q.Encode(), http.StatusSeeOther)
}

// missingGenres: Genres des Titels, die in einer aktiven Erlaubt-Liste fehlen.
// Ist die Liste leer (alle Genres erlaubt), gibt es nichts hinzuzufügen.
func missingGenres(allow []string, genres string) []string {
	if len(allow) == 0 || genres == "" {
		return nil
	}
	have := map[string]bool{}
	for _, g := range allow {
		have[strings.ToLower(strings.TrimSpace(g))] = true
	}
	var out []string
	for _, g := range strings.Split(genres, ",") {
		if g = strings.TrimSpace(g); g != "" && !have[strings.ToLower(g)] {
			have[strings.ToLower(g)] = true
			out = append(out, g)
		}
	}
	return out
}

// bestandClear leert die Liste der übersprungenen Entscheidungen.
func (s *Server) bestandClear(w http.ResponseWriter, r *http.Request) {
	if s.lib == nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	n, err := s.lib.ClearSkipped(ctx)
	if err != nil {
		s.bestandBack(w, r, "Fehler: "+err.Error())
		return
	}
	s.log.Info("Bestand: übersprungene Einträge gelöscht", "anzahl", n)
	http.Redirect(w, r, "/?tab=bestand&msg="+url.QueryEscape(formatInt(n)+" übersprungene Einträge gelöscht – geladene bleiben (Dupe-Gedächtnis)."), http.StatusSeeOther)
}

// bestandForce: „trotzdem laden“ – nur diese Folge/diesen Film oder die ganze Staffel,
// optional Serie verfolgen und Genres in die Erlaubt-Liste aufnehmen.
func (s *Server) bestandForce(w http.ResponseWriter, r *http.Request) {
	if s.lib == nil {
		http.NotFound(w, r)
		return
	}
	if s.dl == nil {
		s.bestandBack(w, r, "FTP ist aus – trotzdem laden geht nur mit dem Download-Teil.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	name := r.FormValue("name")
	d, ok, err := s.lib.Decision(ctx, name)
	if err != nil || !ok {
		s.bestandBack(w, r, "Eintrag nicht gefunden: "+name)
		return
	}
	var msgs []string

	if err := s.dl.ForceLoad(d.Section, d.Name, "von Hand: trotzdem laden"); err != nil {
		s.bestandBack(w, r, d.Name+": "+err.Error())
		return
	}
	msgs = append(msgs, "lädt "+d.Name)

	if d.Series && r.FormValue("scope") == "season" {
		more, err := s.dl.SeasonReleases(ctx, d.Section, d.Name)
		if err != nil {
			msgs = append(msgs, "Staffel nicht gelesen: "+err.Error())
		}
		var n, have, fail int
		for _, rel := range more {
			if h, _ := s.lib.HaveEpisode(ctx, rel, d.Section); h {
				have++
				continue
			}
			if err := s.dl.ForceLoad(d.Section, rel, "von Hand: ganze Staffel"); err != nil {
				fail++
				continue
			}
			n++
		}
		m := "Staffel: " + formatInt(int64(n)) + " weitere Releases"
		if have > 0 {
			m += ", " + formatInt(int64(have)) + " schon vorhanden"
		}
		if fail > 0 {
			m += ", " + formatInt(int64(fail)) + " liefen schon/geladen"
		}
		msgs = append(msgs, m)
	}

	if d.Series && r.FormValue("follow") == "1" {
		title := d.IMDbName
		if title == "" {
			title = d.Name
		}
		if err := s.lib.Follow(ctx, d.Norm, d.TConst, title); err != nil {
			msgs = append(msgs, "Serie nicht verfolgt: "+err.Error())
		} else {
			msgs = append(msgs, title+" wird verfolgt")
		}
	}

	if r.FormValue("genres") == "1" {
		if m, err := s.addAllowGenres(d.Section, d.Genres); err != nil {
			msgs = append(msgs, "Genres nicht gespeichert: "+err.Error())
		} else if m != "" {
			msgs = append(msgs, m)
		}
	}
	s.log.Info("Bestand: trotzdem laden", "release", d.Name, "umfang", r.FormValue("scope"),
		"verfolgen", r.FormValue("follow") == "1", "genres", r.FormValue("genres") == "1")
	s.bestandBack(w, r, strings.Join(msgs, " · "))
}

// addAllowGenres nimmt die fehlenden Genres in die Erlaubt-Liste auf, die für die Section
// gilt (eigene Regeln der Section, sonst global). Greift nach dem automatischen Übernehmen.
func (s *Server) addAllowGenres(section, genres string) (string, error) {
	nc, err := config.LoadFile(s.cfgPath)
	if err != nil {
		return "", err
	}
	sr, own := nc.Library.Sections[section]
	own = own && sr.Mode == config.RulesOwn
	var list *[]string
	if own {
		list = &sr.AllowGenres
	} else {
		list = &nc.Library.AllowGenres
	}
	add := missingGenres(*list, genres)
	if len(add) == 0 {
		return "", nil
	}
	*list = append(*list, add...)
	where := "global"
	if own {
		nc.Library.Sections[section] = sr
		where = "Section " + section
	}
	if err := config.Save(s.cfgPath, nc); err != nil {
		return "", err
	}
	if s.rs != nil {
		s.rs.Request(false)
	}
	return "Genres " + strings.Join(add, ", ") + " erlaubt (" + where + ")", nil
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

// pageURL baut den Link für eine Seite einer der beiden Listen; die jeweils andere
// Liste behält Filter, Suche und Seite.
func (v *bestandView) pageURL(key string, page int) string {
	q := url.Values{"tab": {"bestand"}}
	set := func(k, val string) {
		if val != "" {
			q.Set(k, val)
		}
	}
	set("bf", v.Filter)
	set("bq", v.Q)
	set("fq", v.FQ)
	if v.Page > 1 {
		q.Set("bp", strconv.Itoa(v.Page))
	}
	if v.FPage > 1 {
		q.Set("fp", strconv.Itoa(v.FPage))
	}
	q.Del(key)
	if page > 1 {
		q.Set(key, strconv.Itoa(page))
	}
	return "/?" + q.Encode()
}

// DecURL: Seite der Entscheidungen. FolURL: Seite der Serien-Liste.
func (v *bestandView) DecURL(page int) string { return v.pageURL("bp", page) }
func (v *bestandView) FolURL(page int) string { return v.pageURL("fp", page) }

// FolPages: Seitenzahlen der Serien-Liste für die Leiste.
func (v *bestandView) FolPages() []int {
	out := make([]int, v.FPages)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

// FolAllURL: Serien-Liste ohne Suche, erste Seite.
func (v *bestandView) FolAllURL() string {
	c := *v
	c.FQ, c.FPage = "", 1
	return c.pageURL("fp", 1)
}
