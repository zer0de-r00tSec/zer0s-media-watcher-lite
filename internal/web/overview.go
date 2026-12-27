package web

import (
	"encoding/json"
	"media-watcher/internal/logbuf"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/fetch"
	"media-watcher/internal/irc"
	"media-watcher/internal/state"
)

// Row ist eine Zeile der Übersicht: ein Release vom Announce bis ins Ziel.
type Row struct {
	ID, Name, Section string
	State             string // run, wait, fail, done, dry
	Stage             string
	Percent           int
	Detail            string
	Error             string
	Results           []string
	When              time.Time
	Took              string
	Kind              string // "job" oder "dl" (für Retry)
	Conflict          bool
	Skipped           bool // vom Bestand übersprungen – „trotzdem laden“
	Log               []string
}

func (s *Server) rows() []Row {
	byID := map[string]*Row{}
	var order []*Row
	get := func(id string) *Row {
		if r, ok := byID[id]; ok {
			return r
		}
		r := &Row{ID: id}
		byID[id] = r
		order = append(order, r)
		return r
	}
	if s.dl != nil {
		for _, d := range s.dl.Store().List() {
			r := get(d.ID)
			r.Name, r.Section, r.When, r.Kind = d.Name, d.Local, d.CreatedAt, "dl"
			r.Error = d.Error
			switch d.Status {
			case fetch.Waiting:
				r.State, r.Stage = "wait", "angekündigt"
			case fetch.Queued:
				r.State, r.Stage = "wait", "wartet auf Download"
				if d.Note != "" && strings.Contains(d.Note, "Speicher") {
					r.Detail = d.Note
				}
			case fetch.Downloading:
				r.State, r.Stage, r.Percent = "run", "Download", d.Percent()
				r.Detail = humanSize(d.Bytes) + " / " + humanSize(d.Total)
				if d.SpeedBps > 0 {
					r.Detail += " · " + humanSize(d.SpeedBps) + "/s"
				}
			case fetch.Verifying:
				r.State, r.Stage, r.Percent = "run", "CRC-Prüfung", 100
			case fetch.Failed:
				r.State, r.Stage = "fail", "Download"
			case fetch.DryRun:
				r.State, r.Stage = "dry", "würde laden (Dry-Run)"
				if strings.Contains(d.Note, "überspringen") {
					r.Stage = "würde überspringen (Dry-Run)"
				}
				if i := strings.Index(d.Note, " – "); i > 0 {
					r.Detail = d.Note[i+len(" – "):]
				}
			case fetch.Skipped:
				r.State, r.Stage, r.Detail, r.Skipped = "done", "übersprungen", d.Note, true
			case fetch.Done:
				r.State, r.Stage = "wait", "geladen"
				if !s.cfg.Process.Enabled {
					// ohne Verarbeitung ist der Download das Ende
					r.State, r.Stage, r.Detail = "done", "geladen · "+humanSize(d.Total), d.Note
				}
				if d.Overwrite {
					r.Detail = d.Decision
				}
			}
			r.Took = took(d.StartedAt, d.FinishedAt)
		}
	}
	for _, j := range s.store.List() {
		r := get(j.ID)
		if r.Name == "" {
			r.Name, r.Section, r.When = j.Name, j.Section, j.CreatedAt
		}
		r.Kind, r.Error, r.Results, r.Detail = "job", j.Error, j.Result, ""
		r.Percent = 0
		switch j.Status {
		case state.Queued:
			r.State, r.Stage = "wait", "wartet auf Verarbeitung"
		case state.Running:
			r.State, r.Stage = "run", j.Step
		case state.Failed:
			r.State, r.Stage = "fail", j.Step
			r.Conflict = strings.Contains(j.Error, "existiert bereits")
		case state.Done:
			r.State, r.Stage = "done", "fertig"
			if j.Warning != "" {
				r.Detail = j.Warning
			}
		case state.DryRun:
			r.State, r.Stage = "dry", "Plan (Dry-Run)"
		case state.Ignored:
			r.State, r.Stage = "done", "ignoriert"
		}
		r.Took = took(j.StartedAt, j.FinishedAt)
	}
	out := make([]Row, 0, len(order))
	for _, r := range order {
		if r.State == "fail" && r.Error != "" && r.Detail == "" {
			e := strings.SplitN(r.Error, "\n", 2)[0]
			if len([]rune(e)) > 110 {
				e = string([]rune(e)[:110]) + "…"
			}
			r.Detail = e
		}
		out = append(out, *r)
	}
	rank := map[string]int{"run": 0, "fail": 1, "wait": 2, "dry": 3, "done": 4}
	sort.SliceStable(out, func(a, b int) bool {
		if rank[out[a].State] != rank[out[b].State] {
			return rank[out[a].State] < rank[out[b].State]
		}
		return out[a].When.After(out[b].When)
	})
	return out
}

func took(a, b time.Time) string {
	if a.IsZero() {
		return ""
	}
	if b.IsZero() || b.Before(a) {
		b = time.Now()
	}
	return b.Sub(a).Round(time.Second).String()
}

func humanSize(b int64) string {
	switch {
	case b >= 1<<30:
		return strings.TrimSuffix(strings.TrimSuffix(formatFloat(float64(b)/(1<<30)), "0"), ".") + " GB"
	case b >= 1<<20:
		return formatInt(b>>20) + " MB"
	}
	return formatInt(b>>10) + " KB"
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	tab := r.URL.Query().Get("tab")
	if tab == "" || (tab == "announces" && !s.cfg.Debug) || (tab == "bestand" && s.lib == nil) {
		tab = "aktiv"
	}
	var announces []fetch.AnnounceEntry
	if s.dl != nil {
		announces = s.dl.Announces()
	}
	var raw []irc.RawLine
	if s.irc != nil && tab == "announces" {
		all := r.URL.Query().Get("raw") == "all"
		for _, l := range s.irc.Raw() {
			if (all || l.Wanted) && len(raw) < 150 {
				raw = append(raw, l)
			}
		}
	}
	all := s.rows()
	counts := map[string]int{}
	var list []Row
	for _, row := range all {
		counts[row.State]++
		show := false
		switch tab {
		case "aktiv":
			show = row.State == "run" || row.State == "wait" || row.State == "fail" || row.State == "dry"
		case "fehler":
			show = row.State == "fail"
		case "fertig":
			show = row.State == "done"
		default:
			show = true
		}
		if show && len(list) < 200 {
			row.Log = reverse(s.logs.Lines(60, row.Name))
			list = append(list, row)
		}
	}
	data := map[string]any{"Rows": list, "Tab": tab, "Counts": counts, "Total": len(all),
		"Announces": announces, "AnnounceCount": len(announces), "Debug": s.cfg.Debug,
		"RawAll": r.URL.Query().Get("raw") == "all", "Raw": raw, "HasIRC": s.irc != nil,
		"Msg": r.URL.Query().Get("msg"), "Process": s.cfg.Process.Enabled}
	data["HasBestand"] = s.lib != nil
	if tab == "bestand" {
		data["B"] = s.bestandData(r)
	}
	s.status(data)
	if r.URL.Query().Get("partial") == "1" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = s.tmpl.ExecuteTemplate(w, "rows", data)
		return
	}
	s.render(w, "index", data)
}

// status: Kopfzeile mit IRC/FTP/Scan-Zustand.
func (s *Server) status(data map[string]any) {
	if s.irc != nil {
		st := s.irc.Status()
		data["IRC"] = st
		data["IRCOn"] = true
	}
	if s.dl != nil {
		lp, perr := s.dl.Status()
		data["FTPOn"] = true
		data["Polling"] = s.dl.Polling()
		data["LastPoll"] = lp
		data["PollErr"] = perr
	}
}

func (s *Server) back(w http.ResponseWriter, r *http.Request, msg string) {
	tab := r.FormValue("tab")
	http.Redirect(w, r, "/?tab="+url.QueryEscape(tab)+"&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) retry(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	var err error
	switch r.FormValue("kind") {
	case "dl":
		if s.dl == nil {
			s.back(w, r, "FTP ist aus")
			return
		}
		err = s.dl.Retry(id)
	default:
		err = s.mgr.Retry(id, r.FormValue("overwrite") == "1")
	}
	if err != nil {
		s.back(w, r, "Retry nicht möglich: "+err.Error())
		return
	}
	s.log.Info("Retry", "job", id)
	s.back(w, r, "Neu gestartet: "+id)
}

func (s *Server) forget(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if err := s.mgr.Forget(id); err != nil {
		s.back(w, r, err.Error())
		return
	}
	if s.dl != nil {
		if err := s.dl.Forget(id); err != nil {
			s.back(w, r, err.Error())
			return
		}
	}
	s.back(w, r, "Entfernt: "+id)
}

// check: lokale Ordner und (ohne IRC) die Site sofort prüfen.
func (s *Server) check(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Process.Enabled {
		s.mgr.TriggerScan()
	}
	if s.dl != nil {
		s.dl.TriggerPoll()
	}
	s.back(w, r, "Prüfung angestoßen")
}

func (s *Server) logsPage(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("q")
	lines := s.logs.Lines(800, filter)
	if r.URL.Query().Get("all") != "1" && config.NormLogLevel(s.cfg.LogLevel) != "debug" {
		var f []string
		for _, l := range lines {
			if logbuf.Level(l) != "DEBUG" {
				f = append(f, l)
			}
		}
		lines = f
	}
	lines = reverse(lines)
	if r.URL.Query().Get("partial") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(strings.Join(lines, "\n")))
		return
	}
	data := map[string]any{"Lines": lines, "Filter": filter, "Levels": config.LogLevels,
		"Level": config.NormLogLevel(s.cfg.LogLevel), "LevelLocked": config.EnvLocked()["log_level"],
		"Tage": s.cfg.LogTage, "Alle": r.URL.Query().Get("all") == "1"}
	s.status(data)
	s.render(w, "logs", data)
}

// logClear leert Log-Seite und media-watcher.log.
func (s *Server) logClear(w http.ResponseWriter, r *http.Request) {
	msg := "Log gelöscht"
	if err := s.logs.Clear(); err != nil {
		msg = "Log nicht vollständig gelöscht: " + err.Error()
	}
	s.log.Warn("Log gelöscht über die Oberfläche")
	http.Redirect(w, r, "/log?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// logLevel schaltet das Log-Level sofort um und speichert es (ohne Neustart).
func (s *Server) logLevel(w http.ResponseWriter, r *http.Request) {
	name := config.NormLogLevel(r.FormValue("level"))
	if env := config.EnvLocked()["log_level"]; env != "" {
		http.Redirect(w, r, "/log?msg="+url.QueryEscape("Log-Level ist per "+env+" festgelegt"), http.StatusSeeOther)
		return
	}
	if s.lv != nil {
		s.lv.Set(ParseLevel(name))
	}
	alt := s.cfg.LogLevel
	s.cfg.LogLevel = name
	if err := config.Save(s.cfgPath, s.cfg); err != nil {
		s.cfg.LogLevel = alt
		http.Redirect(w, r, "/log?msg="+url.QueryEscape("Speichern fehlgeschlagen: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.log.Warn("Log-Level geändert", "level", name) // Warn: auch bei Level warn/error sichtbar
	http.Redirect(w, r, "/log?msg="+url.QueryEscape("Log-Level: "+name), http.StatusSeeOther)
}

func (s *Server) apiJobs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.rows())
}

func (s *Server) render(w http.ResponseWriter, name string, data map[string]any) {
	data["Version"] = shortVersion(s.version)
	data["DryRun"] = s.cfg.DryRun
	data["Page"] = name
	data["LoginOn"] = s.loginOn()
	data["Warnings"] = s.cfg.Warnings
	if s.rs != nil && s.rs.Pending() {
		data["RestartPending"] = true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name+".html", data); err != nil {
		s.log.Error("Template", "err", err)
	}
}

func shortVersion(v string) string {
	if len(v) > 7 && !strings.Contains(v, ".") {
		return v[:7]
	}
	return v
}

func reverse(l []string) []string {
	out := make([]string, len(l))
	for i, v := range l {
		out[len(l)-1-i] = v
	}
	return out
}
