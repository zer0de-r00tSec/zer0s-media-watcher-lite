package web

import (
	"context"
	"fmt"
	"media-watcher/internal/notify"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/fetch"
	"media-watcher/internal/irc"
	"media-watcher/internal/pipeline"
)

var presets = []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow"}

var profileLabels = map[string]string{
	"movie": "Filme", "movie4k": "Filme 4K", "series": "Serien",
	"docu_movie": "Doku-Filme", "docu_series": "Doku-Serien",
	"anime_movie": "Anime-Filme", "anime_series": "Anime-Serien",
}

type profileRow struct {
	Name  string
	Label string
	P     config.Profile
}

type testRow struct {
	fetch.SectionMatch
	Kind, Profile, Dest, Rules string
}

// Bezeichnungen der Section-Arten und -Modi
var kindLabels = map[string]string{
	config.KindAuto: "automatisch (Name)", config.KindMovie: "Film", config.KindMovie4K: "Film 4K",
	config.KindSeries: "Serie", config.KindDocu: "Doku (Film oder Serie)",
}

type kindOpt struct{ Value, Label string }

type secRuleRow struct {
	Name string
	R    config.SectionRules
	// Art bei „automatisch“, abgeleitet aus dem Profil der Section (leer = nichts abgeleitet)
	AutoKind string
}

// secRuleRows: eine Zeile je bekannter Section. Ohne eigene Regeln sind die Felder mit
// den globalen Werten vorbelegt – wer auf „eigene“ umstellt, ändert nur, was abweicht.
func secRuleRows(c *config.Config) []secRuleRow {
	var out []secRuleRow
	for _, name := range c.SectionNames() {
		r := c.Library.RulesFor(name)
		row := secRuleRow{Name: name, R: r}
		if r.Kind == config.KindAuto {
			if k := c.SectionKind(name); k != config.KindAuto {
				row.AutoKind = kindLabels[k]
			}
		}
		out = append(out, row)
	}
	return out
}

// rulesLabel: Kurzbeschreibung der Regeln einer Section (Filtertest).
func rulesLabel(c *config.Config, section string) string {
	if !c.Library.Enabled {
		return "Bestand aus"
	}
	r := c.Library.RulesFor(section)
	k := kindLabels[c.SectionKind(section)]
	switch r.Mode {
	case config.RulesOwn:
		return "eigene Regeln · " + k
	case config.RulesOff:
		return "ohne Prüfung · " + k
	}
	return "globale Regeln · " + k
}

func (s *Server) settingsData(c *config.Config, errMsg, msg, testName string) map[string]any {
	var profs []profileRow
	for name, p := range c.Profiles {
		lbl := profileLabels[name]
		if lbl == "" {
			lbl = name
		}
		profs = append(profs, profileRow{Name: name, Label: lbl, P: p})
	}
	order := map[string]int{"movie": 0, "movie4k": 1, "series": 2, "docu_movie": 3, "docu_series": 4, "anime_movie": 5, "anime_series": 6}
	sort.Slice(profs, func(a, b int) bool {
		oa, ok1 := order[profs[a].Name]
		ob, ok2 := order[profs[b].Name]
		if ok1 && ok2 {
			return oa < ob
		}
		return profs[a].Name < profs[b].Name
	})
	var locals, profNames []string
	for k := range c.Sections {
		locals = append(locals, k)
	}
	sort.Strings(locals)
	for _, p := range profs {
		profNames = append(profNames, p.Name)
	}
	// zwei leere Zeilen für neue Sections
	secs := append(append([]config.FTPSection{}, c.FTP.Sections...), config.FTPSection{}, config.FTPSection{})

	var tests []testRow
	if testName != "" {
		for _, m := range fetch.TestName(c, testName) {
			tr := testRow{SectionMatch: m}
			kind, prof := pipeline.ResolveProfile(c, m.Local, testName)
			tr.Kind, tr.Profile, tr.Dest = string(kind), prof, c.Profiles[prof].Dest
			tr.Rules = rulesLabel(c, m.Local)
			tests = append(tests, tr)
		}
	}
	var kinds []kindOpt
	for _, k := range config.SectionKinds {
		kinds = append(kinds, kindOpt{k, kindLabels[k]})
	}
	return map[string]any{
		"SecRules": secRuleRows(c), "Kinds": kinds,
		"C": c, "Profiles": profs, "Locals": locals, "ProfileNames": profNames, "Sections": secs,
		"Presets": presets, "Locked": config.EnvLocked(), "Err": errMsg, "Msg": msg,
		"TestName": testName, "Tests": tests, "LogLevels": config.LogLevels, "LogLevel": config.NormLogLevel(c.LogLevel),
		"HasFTPPass": c.FTP.Password != "", "HasWebPass": c.Web.Password != "", "HasTGToken": c.Telegram.Token != "",
		"HasDBPass": c.Library.DB.Password != "", "HasPlexToken": c.Library.PlexToken != "", "HasOMDb": c.Library.OMDbKey != "",
		"HasIRCPass": c.IRC.ServerPass != "", "HasNickServ": c.IRC.NickServPass != "", "HasFish": c.IRC.FishKey != "",
		"DefaultNew": irc.DefaultNew, "DefaultComplete": irc.DefaultComplete,
		"Busy": s.rs != nil && s.rs.Busy(),
	}
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	d := s.settingsData(s.cfg, "", r.URL.Query().Get("msg"), strings.TrimSpace(r.URL.Query().Get("test")))
	s.status(d)
	s.render(w, "settings", d)
}

func (s *Server) settingsRestart(w http.ResponseWriter, r *http.Request) {
	if s.rs != nil {
		s.rs.Request(true)
	}
	http.Redirect(w, r, "/settings?msg="+url.QueryEscape("Neustart erzwungen – Seite in ein paar Sekunden neu laden."), http.StatusSeeOther)
}

func (s *Server) settingsSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Grundlage ist die Datei (ohne Env-Werte), damit Variablen nicht in die Datei wandern
	nc, err := config.LoadFile(s.cfgPath)
	if err != nil {
		s.render(w, "settings", s.settingsData(s.cfg, "Konfiguration nicht lesbar: "+err.Error(), "", ""))
		return
	}
	if err := applyForm(nc, r); err != nil {
		s.render(w, "settings", s.settingsData(s.withEnv(nc), err.Error(), "", ""))
		return
	}
	v := s.withEnv(nc)
	if err := v.Validate(); err != nil {
		s.render(w, "settings", s.settingsData(s.withEnv(nc), err.Error(), "", ""))
		return
	}
	if err := fetch.CheckFilters(nc); err != nil {
		s.render(w, "settings", s.settingsData(s.withEnv(nc), err.Error(), "", ""))
		return
	}
	if err := config.Save(s.cfgPath, nc); err != nil {
		s.render(w, "settings", s.settingsData(s.withEnv(nc), "Speichern fehlgeschlagen: "+err.Error(), "", ""))
		return
	}
	s.log.Info("Einstellungen gespeichert")
	msg := "Gespeichert."
	if s.rs != nil {
		if s.rs.Busy() {
			msg = "Gespeichert – wird übernommen, sobald laufende Downloads/Encodes fertig sind."
		}
		s.rs.Request(false)
	}
	http.Redirect(w, r, "/settings?t="+url.QueryEscape(r.FormValue("t"))+"&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// applyForm überträgt die Formularwerte in die Konfiguration.
func applyForm(c *config.Config, r *http.Request) error {
	f := r.PostForm
	on := func(k string) bool { return f.Get(k) == "1" }
	num := func(k string, dst *int, min, max int) error {
		v := strings.TrimSpace(f.Get(k))
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			return fmt.Errorf("%s: Zahl zwischen %d und %d erwartet", k, min, max)
		}
		*dst = n
		return nil
	}
	locked := config.EnvLocked()
	var errs []error

	if locked["dry_run"] == "" {
		c.DryRun = on("dry_run")
	}
	if locked["web_login"] == "" {
		c.Web.Login = on("web_login")
	}
	if locked["process_enabled"] == "" && f.Has("process_shown") {
		c.Process.Enabled = on("process_enabled")
	}
	c.DoneRoot = strings.TrimSpace(f.Get("done_root"))
	c.Debug = on("debug")
	if locked["log_level"] == "" {
		c.LogLevel = config.NormLogLevel(f.Get("log_level"))
	}
	errs = append(errs, num("log_tage", &c.LogTage, 0, 30))
	c.Telegram.Enabled = on("tg_enabled")
	c.Telegram.NotifySuccess = on("tg_success")

	// Felder der Verarbeitung stehen nur im Formular, wenn das Modul an ist
	if f.Has("proc_fields") {
		errs = append(errs, num("workers", &c.Workers, 1, 16), num("encode_workers", &c.EncodeWorkers, 1, 8),
			num("encode_nice", &c.EncodeNice, 0, 19), num("settle_sec", &c.SettleSec, 0, 3600))
		c.Classify.Enabled = on("classify_enabled")
		c.Classify.Override = on("classify_override")
		if v := f.Get("conflict"); v == "skip" || v == "overwrite" {
			c.Transfer.Conflict = v
		}
		c.Subs.ForcedOnly = on("subs_forced")
		c.Subs.Langs = splitList(f.Get("subs_langs"))
	}

	// Profile
	for name, p := range c.Profiles {
		k := "p_" + name + "_"
		if v := strings.TrimSpace(f.Get(k + "dest")); v != "" {
			p.Dest = v
		}
		if v := f.Get(k + "db"); v == "TheMovieDB" || v == "TheTVDB" {
			p.DB = v
		}
		if v := f.Get(k + "mode"); v != "" {
			p.Encode.Mode = v
		}
		errs = append(errs, num(k+"crf", &p.Encode.CRF, 0, 51))
		if v := f.Get(k + "preset"); v != "" {
			p.Encode.Preset = v
		}
		c.Profiles[name] = p
	}

	// FTP
	ft := &c.FTP
	if locked["ftp_enabled"] == "" {
		ft.Enabled = on("ftp_enabled")
	}
	if locked["ftp_host"] == "" {
		ft.Host = strings.TrimSpace(f.Get("ftp_host"))
	}
	if locked["ftp_port"] == "" {
		errs = append(errs, num("ftp_port", &ft.Port, 1, 65535))
	}
	if locked["ftp_user"] == "" {
		ft.User = strings.TrimSpace(f.Get("ftp_user"))
	}
	if v := f.Get("ftp_tls"); v == "explicit" || v == "none" {
		ft.TLS = v
	}
	ft.InsecureSkipVerify = on("ftp_insecure")
	ft.ProtectData = on("ftp_protect")
	ft.PassiveUseHost = on("ftp_pasvhost")
	ft.Backfill = on("ftp_backfill")
	ft.SkipNuked = on("ftp_skipnuked")
	ft.SkipFiles = lines(f.Get("ftp_skipfiles"))
	ft.SkipDirs = lines(f.Get("ftp_skipdirs"))
	ft.Poll = on("ftp_pollon")
	ft.ArchiveRoot = strings.TrimSpace(f.Get("ftp_archive"))

	// IRC
	ic := &c.IRC
	ic.Enabled = on("irc_enabled")
	ic.Server = strings.TrimSpace(f.Get("irc_server"))
	errs = append(errs, num("irc_port", &ic.Port, 1, 65535))
	ic.TLS = on("irc_tls")
	ic.Insecure = on("irc_insecure")
	ic.Nick = strings.TrimSpace(f.Get("irc_nick"))
	ic.Bots = splitList(f.Get("irc_bots"))
	ic.SiteInvite = on("irc_invite")
	ic.Channels = lines(f.Get("irc_channels"))
	ic.ConnectCommands = lines(f.Get("irc_cmds"))
	ic.NewRegex = strings.TrimSpace(f.Get("irc_newre"))
	ic.CompleteRegex = strings.TrimSpace(f.Get("irc_completere"))
	if _, err := irc.NewParser(ic.NewRegex, ic.CompleteRegex, nil); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, num("ftp_poll", &ft.PollIntervalSec, 15, 3600), num("ftp_conns", &ft.Connections, 1, 8),
		num("ftp_minfree", &ft.MinFreeGB, 0, 10000), num("ftp_maxtries", &ft.MaxAttempts, 1, 500),
		num("ftp_retrydelay", &ft.RetryDelaySec, 0, 3600))

	// Bestand
	lb := &c.Library
	if locked["library_enabled"] == "" {
		lb.Enabled = on("lib_enabled")
	}
	if locked["db_host"] == "" {
		lb.DB.Host = strings.TrimSpace(f.Get("lib_host"))
	}
	if locked["db_port"] == "" {
		errs = append(errs, num("lib_port", &lb.DB.Port, 1, 65535))
	}
	if locked["db_user"] == "" {
		lb.DB.User = strings.TrimSpace(f.Get("lib_user"))
	}
	if locked["db_name"] == "" {
		lb.DB.Name = strings.TrimSpace(f.Get("lib_db"))
	}
	if locked["plex_url"] == "" {
		lb.PlexURL = strings.TrimSpace(f.Get("lib_plexurl"))
	}
	if v := strings.TrimSpace(strings.ReplaceAll(f.Get("lib_minrating"), ",", ".")); v != "" {
		r, err := strconv.ParseFloat(v, 64)
		if err != nil || r < 0 || r > 10 {
			errs = append(errs, fmt.Errorf("IMDb mindestens: Zahl zwischen 0 und 10 erwartet"))
		} else {
			lb.MinRating = r
		}
	}
	errs = append(errs, num("lib_minvotes", &lb.MinVotes, 0, 10000000), num("lib_imdbhour", &lb.IMDbHour, -1, 23),
		num("lib_plexhour", &lb.PlexHour, -1, 23))
	if v := f.Get("lib_unrated"); v == "grab" || v == "skip" {
		lb.Unrated = v
	}
	if v := f.Get("lib_unknown"); v == "bluray" || v == "web" {
		lb.UnknownSource = v
	}
	lb.ExcludeGenres = nil
	for _, g := range strings.Split(f.Get("lib_genres"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			lb.ExcludeGenres = append(lb.ExcludeGenres, g)
		}
	}
	lb.SeriesFromS01 = on("lib_s01")
	lb.SeriesAllowOnly = on("lib_serienliste")
	lb.AllowGenres = nil
	for _, g := range strings.Split(f.Get("lib_allow"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			lb.AllowGenres = append(lb.AllowGenres, g)
		}
	}

	// Regeln je Section
	if f.Has("lr_count") {
		errs = append(errs, applySectionRules(lb, f))
	}

	n, _ := strconv.Atoi(f.Get("sec_count"))
	var secs []config.FTPSection
	for i := 0; i < n; i++ {
		k := fmt.Sprintf("sec_%d_", i)
		remote := strings.TrimSpace(f.Get(k + "remote"))
		if remote == "" || on(k+"delete") {
			continue
		}
		if !strings.HasPrefix(remote, "/") {
			remote = "/" + remote
		}
		en := on(k + "enabled")
		var filters []string
		for _, line := range strings.Split(f.Get(k+"filters"), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				filters = append(filters, line)
			}
		}
		var old config.FTPSection
		for _, o := range ft.Sections {
			if o.Remote == remote {
				old = o
			}
		}
		local := strings.TrimSpace(f.Get(k + "local"))
		if local == "" {
			local = strings.TrimPrefix(remote[strings.LastIndex(remote, "/"):], "/")
		}
		secs = append(secs, config.FTPSection{Enabled: &en, Remote: remote, Local: local,
			Filters: filters, Exclude: old.Exclude})
	}
	ft.Sections = secs

	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// applySectionRules übernimmt die Karte „Regeln je Section“. Sections mit globalen
// Regeln und automatischer Art werden nicht gespeichert.
func applySectionRules(lb *config.Library, f url.Values) error {
	n, _ := strconv.Atoi(f.Get("lr_count"))
	out := map[string]config.SectionRules{}
	for i := 0; i < n; i++ {
		k := fmt.Sprintf("lr_%d_", i)
		name := strings.TrimSpace(f.Get(k + "name"))
		if name == "" {
			continue
		}
		sr := config.SectionRules{Mode: f.Get(k + "mode"), Kind: f.Get(k + "kind")}
		if sr.Mode == "" {
			sr.Mode = config.RulesGlobal
		}
		if sr.Kind == "" {
			sr.Kind = config.KindAuto
		}
		if sr.Mode == config.RulesOwn {
			if v := strings.TrimSpace(strings.ReplaceAll(f.Get(k+"minrating"), ",", ".")); v != "" {
				r, err := strconv.ParseFloat(v, 64)
				if err != nil || r < 0 || r > 10 {
					return fmt.Errorf("%s – IMDb mindestens: Zahl zwischen 0 und 10 erwartet", name)
				}
				sr.MinRating = r
			}
			if v := strings.TrimSpace(f.Get(k + "minvotes")); v != "" {
				m, err := strconv.Atoi(v)
				if err != nil || m < 0 {
					return fmt.Errorf("%s – Stimmen mindestens: Zahl ab 0 erwartet", name)
				}
				sr.MinVotes = m
			}
			sr.Unrated = f.Get(k + "unrated")
			sr.AllowGenres = commaList(f.Get(k + "allow"))
			sr.ExcludeGenres = commaList(f.Get(k + "exclude"))
			sr.SeriesAllowOnly = f.Get(k+"serienliste") == "1"
			sr.SeriesFromS01 = f.Get(k+"s01") == "1"
		}
		if sr.Mode == config.RulesGlobal && sr.Kind == config.KindAuto {
			continue
		}
		out[name] = sr
	}
	if len(out) == 0 {
		out = nil
	}
	lb.Sections = out
	return nil
}

func commaList(s string) []string {
	var out []string
	for _, g := range strings.Split(s, ",") {
		if g = strings.TrimSpace(g); g != "" {
			out = append(out, g)
		}
	}
	return out
}

// withEnv: Kopie mit Umgebungsvariablen (für Anzeige und Prüfung).
func (s *Server) withEnv(c *config.Config) *config.Config {
	v := c.Clone()
	config.ApplyEnv(v)
	v.Tools = s.cfg.Tools
	return v
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for _, l := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' }) {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// telegramTest: Testnachricht mit dem laufenden Token und der Chat-ID (auch wenn Telegram aus ist).
func (s *Server) telegramTest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	msg := "Testnachricht verschickt – schau in Telegram nach."
	if err := notify.New(s.cfg.Telegram, s.log).Test(ctx); err != nil {
		msg = "Testnachricht fehlgeschlagen: " + err.Error()
		s.log.Warn("Telegram-Test fehlgeschlagen", "err", err)
	} else {
		s.log.Info("Telegram-Testnachricht verschickt")
	}
	http.Redirect(w, r, "/settings?t=notify&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}
