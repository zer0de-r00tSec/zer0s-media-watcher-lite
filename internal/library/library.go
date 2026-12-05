// Package library kennt den Bestand: IMDb-Daten (Genres, Rating), den Plex-Bestand
// und alle bisher geladenen Releases. Daraus entscheidet es, ob ein neues Release
// geladen wird (neu, Upgrade, REPACK) oder ein Dupe ist.
package library

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"media-watcher/internal/mariadb"
	"media-watcher/internal/release"
)

type Config struct {
	DB mariadb.Config
	// IMDb-Datasets (https://datasets.imdbws.com), täglich zur Stunde IMDbHour (-1 = aus)
	IMDbURL  string
	IMDbHour int
	// OMDb-API-Key: Rückfall für Titel, die noch nicht im Dataset stehen (leer = aus)
	OMDbKey string
	// Plex: Basis-URL und Token, täglicher Abgleich zur Stunde PlexHour (-1 = aus)
	PlexURL   string
	PlexToken string
	PlexHour  int
	Rules     Rules
	// Regeln je Section (lokaler Ordner); fehlt eine Section, gelten Rules und Art „auto“.
	Sections map[string]SectionRules
}

// Arten einer Section (siehe config.SectionKinds)
const (
	KindAuto    = "auto"
	KindMovie   = "movie"
	KindMovie4K = "movie4k"
	KindSeries  = "series"
	KindDocu    = "docu"
)

// SectionRules: Regeln einer Section.
type SectionRules struct {
	Off   bool   // ohne Prüfung laden
	Kind  string // auto | movie | movie4k | series | docu
	Rules Rules
}

// rulesFor liefert die Regeln einer Section (unbekannt = globale Regeln, Art auto).
func (l *Library) rulesFor(section string) SectionRules {
	sr, ok := l.cfg.Sections[section]
	if !ok {
		return SectionRules{Kind: KindAuto, Rules: l.cfg.Rules}
	}
	if sr.Rules.UnknownSource == "" {
		sr.Rules.UnknownSource = l.cfg.Rules.UnknownSource
	}
	if sr.Rules.Unrated == "" {
		sr.Rules.Unrated = l.cfg.Rules.Unrated
	}
	return sr
}

// ApplyKind erzwingt die Art der Section am erkannten Release: in einer Film-Section
// ist alles ein Film, in der 4K-Section gehört alles zur 4K-Sammlung, in einer
// Serien-Section ist alles eine Serie. auto und docu lassen den Namen entscheiden.
func ApplyKind(rel release.Info, kind string) release.Info {
	switch kind {
	case KindMovie:
		rel.Series, rel.Season, rel.Episode = false, 0, 0
	case KindMovie4K:
		rel.Series, rel.Season, rel.Episode = false, 0, 0
		rel.UHD = true
	case KindSeries:
		rel.Series = true
	}
	return rel
}

type Status struct {
	DBErr        string
	IMDbLast     time.Time
	IMDbTitles   int
	IMDbErr      string
	IMDbRunning  bool
	PlexLast     time.Time
	PlexMovies   int
	PlexEpisodes int
	PlexErr      string
	PlexRunning  bool
}

type Library struct {
	cfg  Config
	db   *mariadb.DB
	log  *slog.Logger
	http *http.Client

	imdbTrigger chan struct{}
	plexTrigger chan struct{}

	mu       sync.Mutex
	st       Status
	ready    bool
	omdbMiss map[string]time.Time
}

func New(cfg Config, log *slog.Logger) *Library {
	if cfg.IMDbURL == "" {
		cfg.IMDbURL = "https://datasets.imdbws.com"
	}
	if cfg.Rules.UnknownSource == "" {
		cfg.Rules.UnknownSource = release.BluRay
	}
	return &Library{cfg: cfg, db: mariadb.Open(cfg.DB), log: log.With("modul", "bestand"),
		http:        &http.Client{Timeout: 0},
		imdbTrigger: make(chan struct{}, 1), plexTrigger: make(chan struct{}, 1),
		omdbMiss: map[string]time.Time{}}
}

func (l *Library) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st
}

func (l *Library) setStatus(fn func(*Status)) {
	l.mu.Lock()
	fn(&l.st)
	l.mu.Unlock()
}

func (l *Library) Ready() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ready
}

// TriggerIMDb / TriggerPlex: Abgleich sofort starten (Oberfläche).
func (l *Library) TriggerIMDb() {
	select {
	case l.imdbTrigger <- struct{}{}:
	default:
	}
}

func (l *Library) TriggerPlex() {
	select {
	case l.plexTrigger <- struct{}{}:
	default:
	}
}

// Run legt die Tabellen an und startet die täglichen Abgleiche.
func (l *Library) Run(ctx context.Context) {
	defer l.db.Close()
	for {
		err := l.migrate(ctx)
		if err == nil {
			break
		}
		l.setStatus(func(s *Status) { s.DBErr = err.Error() })
		l.log.Error("Datenbank nicht erreichbar – neuer Versuch in 1 min", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
	l.mu.Lock()
	l.ready = true
	l.st.DBErr = ""
	l.mu.Unlock()
	l.loadStatus(ctx)
	l.log.Info("Bestand bereit", "imdb_titel", l.Status().IMDbTitles, "plex_filme", l.Status().PlexMovies, "plex_episoden", l.Status().PlexEpisodes)

	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(2)
	go func() {
		defer wg.Done()
		l.loop(ctx, "imdb", l.cfg.IMDbHour, l.imdbTrigger, l.importIMDb)
	}()
	go func() {
		defer wg.Done()
		if l.cfg.PlexURL == "" || l.cfg.PlexToken == "" {
			if l.cfg.PlexHour >= 0 {
				l.log.Warn("Plex-Abgleich aus: URL oder Token fehlt (MW_PLEX_URL / MW_PLEX_TOKEN)")
			}
			return
		}
		l.loop(ctx, "plex", l.cfg.PlexHour, l.plexTrigger, l.syncPlex)
	}()
}

// loop führt job täglich zur Stunde hour aus; beim Start sofort, wenn der letzte Lauf
// älter als 26 Stunden ist.
func (l *Library) loop(ctx context.Context, name string, hour int, trigger chan struct{}, job func(context.Context) error) {
	run := func() {
		start := time.Now()
		if err := job(ctx); err != nil && ctx.Err() == nil {
			l.log.Error("Abgleich fehlgeschlagen", "was", name, "err", err)
		} else if err == nil {
			l.setMeta(ctx, name+"_last", time.Now().Format(time.RFC3339))
			l.log.Info("Abgleich fertig", "was", name, "dauer", time.Since(start).Round(time.Second))
		}
	}
	last, _ := time.Parse(time.RFC3339, l.meta(ctx, name+"_last"))
	if hour >= 0 && time.Since(last) > 26*time.Hour {
		run()
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-trigger:
			run()
		case now := <-t.C:
			if hour < 0 || now.Hour() != hour {
				continue
			}
			last, _ := time.Parse(time.RFC3339, l.meta(ctx, name+"_last"))
			if last.Local().Format("2006-01-02") != now.Format("2006-01-02") || now.Sub(last) > 20*time.Hour {
				run()
			}
		}
	}
}

func (l *Library) loadStatus(ctx context.Context) {
	count := func(q string) int {
		r, err := l.db.Query(ctx, q)
		if err != nil || len(r.Rows) == 0 {
			return 0
		}
		return int(r.Rows[0].Int(0))
	}
	imdbLast, _ := time.Parse(time.RFC3339, l.meta(ctx, "imdb_last"))
	plexLast, _ := time.Parse(time.RFC3339, l.meta(ctx, "plex_last"))
	titles := count("SELECT COUNT(*) FROM mw_titles")
	movies := count("SELECT COUNT(*) FROM mw_library WHERE kind = 'movie'")
	eps := count("SELECT COUNT(*) FROM mw_library WHERE kind = 'episode'")
	l.setStatus(func(s *Status) {
		s.IMDbLast, s.PlexLast = imdbLast, plexLast
		s.IMDbTitles, s.PlexMovies, s.PlexEpisodes = titles, movies, eps
	})
}

// ── Prüfung eines Releases ───────────────────────────────────────────────────

// Check entscheidet über ein Release. nfo ist der Text der NFO (darin steht meist der
// IMDb-Link). record=false: nur prüfen, nichts speichern (Dry-Run).
// Ist die Datenbank nicht erreichbar, wird geladen (lieber ein Dupe als ein verpasster Release).
func (l *Library) Check(ctx context.Context, name, section, nfo string, record bool) (Verdict, *Title) {
	sr := l.rulesFor(section)
	rel := ApplyKind(release.Parse(name), sr.Kind)
	if !l.Ready() {
		return Verdict{Action: Grab, Reason: "Bestand (MariaDB) nicht bereit – ohne Prüfung geladen"}, nil
	}
	if sr.Off {
		v := Verdict{Action: Grab, Reason: "Section " + section + " ohne Bestand-Prüfung"}
		if record {
			l.record(ctx, name, section, rel, nil, v)
		}
		return v, nil
	}
	tt := release.IMDbID(nfo)
	title := l.lookup(ctx, tt, rel)
	if title != nil && title.TConst != "" {
		tt = title.TConst
	}
	have, known, err := l.holdings(ctx, rel, tt, name)
	listed := false
	if err == nil && rel.Series && sr.Rules.SeriesAllowOnly {
		listed, err = l.isListed(ctx, rel, tt)
	}
	if err != nil {
		l.log.Warn("Bestand nicht lesbar – ohne Prüfung geladen", "release", name, "err", err)
		return Verdict{Action: Grab, Reason: "Bestand nicht lesbar – ohne Prüfung geladen"}, title
	}
	v := Decide(Candidate{Rel: rel, Title: title, SeriesKnown: known, SeriesListed: listed}, have, sr.Rules)
	if title != nil {
		v.Reason += " · " + title.String()
	}
	if record {
		l.record(ctx, name, section, rel, title, v)
	}
	return v, title
}

// Finished meldet das Ende eines Downloads (ok=false: fehlgeschlagen, zählt nicht als Bestand).
// Ein übersprungenes Release, das von Hand geladen wurde, zählt danach als Bestand.
func (l *Library) Finished(name string, ok bool) {
	if !l.Ready() {
		return
	}
	st := "done"
	if !ok {
		st = "failed"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// übersprungen, aber von Hand geladen ("trotzdem laden"): zählt ab jetzt als Bestand.
	// MariaDB wertet SET von links nach rechts aus – reason muss vor decision stehen.
	if _, err := l.db.Exec(ctx, `UPDATE mw_releases SET
  reason = IF(decision = 'skip', LEFT(CONCAT('von Hand geladen – ', reason), 255), reason),
  decision = IF(decision = 'skip', 'grab', decision),
  status = ?, updated_at = ? WHERE name = ?`, st, time.Now(), name); err != nil {
		l.log.Warn("Status nicht gespeichert", "release", name, "err", err)
	}
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(i int) any {
	if i == 0 {
		return nil
	}
	return i
}

func kindOf(rel release.Info) string {
	if rel.Series {
		return "series"
	}
	return "movie"
}

func (l *Library) record(ctx context.Context, name, section string, rel release.Info, t *Title, v Verdict) {
	st := "grabbed"
	if !v.Load() {
		st = "skipped"
	}
	var tt, imdbTitle, genres string
	var rating, votes any
	if t != nil {
		tt, imdbTitle, genres = t.TConst, t.Name, strings.Join(t.Genres, ",")
		if t.Votes > 0 {
			rating, votes = t.Rating, t.Votes
		}
	}
	reason := v.Reason
	if len(reason) > 250 {
		reason = reason[:250]
	}
	now := time.Now()
	_, err := l.db.Exec(ctx, `INSERT INTO mw_releases (name, section, kind, tconst, imdb_title, norm, year, season, episode,
  source, uhd, repack, rating, votes, genres, decision, reason, status, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON DUPLICATE KEY UPDATE section=VALUES(section), tconst=VALUES(tconst), imdb_title=VALUES(imdb_title),
  rating=VALUES(rating), votes=VALUES(votes), genres=VALUES(genres), decision=VALUES(decision),
  reason=VALUES(reason), status=VALUES(status), updated_at=VALUES(updated_at)`,
		trunc(name, 255), section, kindOf(rel), nullStr(tt), trunc(imdbTitle, 512), trunc(rel.Norm, 255), nullInt(rel.Year),
		rel.Season, rel.Episode, rel.Source, rel.UHD, rel.Repack, rating, votes, trunc(genres, 128),
		v.Action, reason, st, now, now)
	if err != nil {
		l.log.Warn("Entscheidung nicht gespeichert", "release", name, "err", err)
	}
	if v.Follow {
		show := rel.Title
		if t != nil && t.Name != "" {
			show = t.Name
		}
		if err := l.Follow(ctx, rel.Norm, tt, show); err != nil {
			l.log.Warn("Serie nicht verfolgt", "serie", show, "err", err)
		} else {
			l.log.Info("neue Serie wird verfolgt", "serie", show, "imdb", tt)
		}
	}
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n-- // keine UTF-8-Zeichen zerschneiden
	}
	return s[:n]
}

// Follow verfolgt eine Serie (auch von Hand über die Oberfläche).
func (l *Library) Follow(ctx context.Context, norm, tt, title string) error {
	if norm == "" {
		norm = release.Normalize(title)
	}
	if norm == "" {
		return fmt.Errorf("kein Titel")
	}
	_, err := l.db.Exec(ctx, "INSERT INTO mw_follows (norm, tconst, title, since) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE tconst = COALESCE(VALUES(tconst), tconst)",
		trunc(norm, 255), nullStr(tt), trunc(title, 512), time.Now())
	return err
}

func (l *Library) Unfollow(ctx context.Context, norm string) error {
	_, err := l.db.Exec(ctx, "DELETE FROM mw_follows WHERE norm = ?", norm)
	return err
}

// holdings liefert, was zum Release schon da ist; known: Serie ist verfolgt oder im Bestand.
func (l *Library) holdings(ctx context.Context, rel release.Info, tt, self string) ([]Holding, bool, error) {
	ttArg := nullStr(tt)
	if tt == "" && rel.Norm == "" {
		return nil, false, nil // nichts, woran man vergleichen könnte
	}
	var out []Holding
	if !rel.Series {
		y1, y2 := 0, 9999
		if rel.Year > 0 {
			y1, y2 = rel.Year-1, rel.Year+1
		}
		r, err := l.db.Query(ctx, `SELECT 'plex', title, source, uhd, 0, season, episode FROM mw_library
  WHERE kind = 'movie' AND (tconst = ? OR ((norm = ? OR norm_orig = ?) AND (year IS NULL OR year BETWEEN ? AND ?)))
UNION ALL
SELECT 'download', name, source, uhd, repack, season, episode FROM mw_releases
  WHERE kind = 'movie' AND status IN ('grabbed','done') AND name <> ?
    AND (tconst = ? OR (norm = ? AND (year IS NULL OR year BETWEEN ? AND ?)))`,
			ttArg, rel.Norm, rel.Norm, y1, y2, self, ttArg, rel.Norm, y1, y2)
		if err != nil {
			return nil, false, err
		}
		return toHoldings(r), false, nil
	}

	epCond := ""
	if rel.Episode > 0 {
		epCond = " AND (episode = " + strconv.Itoa(rel.Episode) + " OR episode = 0)"
	}
	r, err := l.db.Query(ctx, `SELECT 'plex', title, source, uhd, 0, season, episode FROM mw_library
  WHERE kind = 'episode' AND (tconst = ? OR norm = ? OR norm_orig = ?) AND season = ?`+epCond+`
UNION ALL
SELECT 'download', name, source, uhd, repack, season, episode FROM mw_releases
  WHERE kind = 'series' AND status IN ('grabbed','done') AND name <> ? AND (tconst = ? OR norm = ?) AND season = ?`+epCond,
		ttArg, rel.Norm, rel.Norm, rel.Season, self, ttArg, rel.Norm, rel.Season)
	if err != nil {
		return nil, false, err
	}
	out = toHoldings(r)
	if len(out) > 0 {
		return out, true, nil
	}
	k, err := l.db.Query(ctx, `SELECT 1 FROM mw_follows WHERE tconst = ? OR norm = ?
UNION ALL SELECT 1 FROM (SELECT 1 FROM mw_library WHERE kind = 'episode' AND (tconst = ? OR norm = ? OR norm_orig = ?) LIMIT 1) a
UNION ALL SELECT 1 FROM (SELECT 1 FROM mw_releases WHERE kind = 'series' AND status IN ('grabbed','done') AND name <> ? AND (tconst = ? OR norm = ?) LIMIT 1) b
LIMIT 1`, ttArg, rel.Norm, ttArg, rel.Norm, rel.Norm, self, ttArg, rel.Norm)
	if err != nil {
		return nil, false, err
	}
	return out, len(k.Rows) > 0, nil
}

// isListed: Serie steht auf der Serien-Liste (per IMDb-ID oder Titel).
func (l *Library) isListed(ctx context.Context, rel release.Info, tt string) (bool, error) {
	r, err := l.db.Query(ctx, "SELECT 1 FROM mw_follows WHERE tconst = ? OR norm = ? LIMIT 1", nullStr(tt), rel.Norm)
	if err != nil {
		return false, err
	}
	return len(r.Rows) > 0, nil
}

// FollowFromPlex übernimmt alle Serien aus dem Plex-Bestand in die Serien-Liste.
func (l *Library) FollowFromPlex(ctx context.Context) (int, error) {
	r, err := l.db.Exec(ctx, `INSERT IGNORE INTO mw_follows (norm, tconst, title, since)
SELECT norm, MAX(tconst), MAX(title), ? FROM mw_library WHERE kind = 'episode' AND norm <> '' GROUP BY norm`, time.Now())
	return int(r.AffectedRows), err
}

func toHoldings(r mariadb.Result) []Holding {
	var out []Holding
	for _, row := range r.Rows {
		out = append(out, Holding{From: row.Str(0), Name: row.Str(1), Source: row.Str(2), UHD: row.Int(3) == 1,
			Repack: row.Int(4) == 1, Season: int(row.Int(5)), Episode: int(row.Int(6))})
	}
	return out
}

// ── Titel nachschlagen ───────────────────────────────────────────────────────

var movieTypes = "'movie','tvMovie','video','tvSpecial'"
var seriesTypes = "'tvSeries','tvMiniSeries'"

const titleCols = "tconst, type, title, year, genres, COALESCE(rating, 0), COALESCE(votes, 0)"

func rowTitle(row mariadb.Row) *Title {
	t := &Title{TConst: row.Str(0), Type: row.Str(1), Name: row.Str(2), Year: int(row.Int(3)),
		Rating: row.Float(5), Votes: int(row.Int(6))}
	if g := row.Str(4); g != "" && g != `\N` {
		t.Genres = strings.Split(g, ",")
	}
	return t
}

// lookup sucht IMDb-Daten: per ID (aus der NFO) oder – ohne ID – per Titel und Jahr.
func (l *Library) lookup(ctx context.Context, tt string, rel release.Info) *Title {
	if tt != "" {
		r, err := l.db.Query(ctx, "SELECT "+titleCols+" FROM mw_titles WHERE tconst = ? UNION ALL SELECT "+titleCols+" FROM mw_omdb WHERE tconst = ? LIMIT 1", tt, tt)
		if err == nil && len(r.Rows) > 0 {
			return rowTitle(r.Rows[0])
		}
		if t := l.omdb(ctx, url1("i", tt)); t != nil {
			if t.Type == "episode" && t.seriesID != "" && t.seriesID != tt {
				return l.lookup(ctx, t.seriesID, rel) // NFO verlinkt die Episode – wir wollen die Serie
			}
			return &t.Title
		}
		return &Title{TConst: tt} // ID bekannt, aber keine Daten: zählt als "ohne Rating"
	}
	if rel.Norm == "" {
		return nil
	}
	types, yearCond := movieTypes, ""
	var args = []any{rel.Norm, rel.Norm}
	if rel.Series {
		types = seriesTypes
	} else if rel.Year > 0 {
		yearCond = " AND year BETWEEN ? AND ?"
		args = append(args, rel.Year-1, rel.Year+1)
	}
	r, err := l.db.Query(ctx, "SELECT "+titleCols+" FROM mw_titles WHERE (norm = ? OR norm_orig = ?) AND type IN ("+types+")"+yearCond+" ORDER BY votes DESC LIMIT 1", args...)
	if err == nil && len(r.Rows) > 0 {
		return rowTitle(r.Rows[0])
	}
	typ := "movie"
	if rel.Series {
		typ = "series"
	}
	q := url1("t", rel.Title) + "&type=" + typ
	if rel.Year > 0 && !rel.Series {
		q += "&y=" + strconv.Itoa(rel.Year)
	}
	if t := l.omdb(ctx, q); t != nil {
		return &t.Title
	}
	return nil
}
