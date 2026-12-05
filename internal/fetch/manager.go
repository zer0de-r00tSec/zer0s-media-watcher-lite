package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/ftp"
	"media-watcher/internal/notify"
	"media-watcher/internal/sfv"
)

type section struct {
	cfg  config.FTPSection
	rule Rule
}

// Manager pollt die Site, wählt passende Releases aus und lädt sie nacheinander.
// Nach erfolgreicher SFV-Prüfung legt er den Complete-Marker an – ab da übernimmt
// die normale Pipeline (Entpacken, Encode, FileBot, Transfer).
type Manager struct {
	cfg      *config.Config
	log      *slog.Logger
	store    *Store
	notify   *notify.Notifier
	sections []section
	complete *regexp.Regexp
	skipDirs map[string]bool

	queue   chan string
	trigger chan struct{}

	mu       sync.Mutex
	queued   map[string]bool
	skipped  map[string]bool // passt nicht zum Filter (nur im Speicher)
	lastPoll time.Time
	journal  []AnnounceEntry
	lastErr  string
	dialFn   func(ctx context.Context) (*ftp.Client, error)
	gate     Gate
	// simLimit: gelernte Höchstzahl paralleler Downloads (Site-Limit), 0 = unbekannt
	simLimit atomic.Int32
}

// Gate prüft ein Release vor dem Download gegen den Bestand (IMDb, Plex, Dupes).
// nfo ist der Inhalt der NFO(s) des Releases. record=false: nur prüfen (Dry-Run).
type Gate interface {
	Check(ctx context.Context, name, section, nfo string, record bool) (load, overwrite bool, reason string)
	Finished(name string, ok bool)
}

// SetGate schaltet die Bestandsprüfung ein (vor Run aufrufen).
func (m *Manager) SetGate(g Gate) { m.gate = g }

// WantsOverwrite: Release ist ein Upgrade/REPACK – vorhandene Zieldateien ersetzen.
func (m *Manager) WantsOverwrite(local, name string) bool {
	d, ok := m.store.Get(local + "/" + name)
	return ok && d.Overwrite
}

func NewManager(cfg *config.Config, store *Store, log *slog.Logger, n *notify.Notifier) (*Manager, error) {
	now := time.Now()
	var global []*regexp.Regexp
	for _, e := range cfg.FTP.Exclude {
		re, err := regexp.Compile(e)
		if err != nil {
			return nil, fmt.Errorf("ftp.exclude %q: %w", e, err)
		}
		global = append(global, re)
	}
	m := &Manager{cfg: cfg, log: log.With("modul", "ftp"), store: store, notify: n,
		queue: make(chan string, 1000), trigger: make(chan struct{}, 1),
		queued: map[string]bool{}, skipped: map[string]bool{}, skipDirs: map[string]bool{}}
	for _, d := range cfg.FTP.SkipDirs {
		m.skipDirs[strings.ToLower(d)] = true
	}
	re, err := regexp.Compile(cfg.FTP.CompleteRegex)
	if err != nil {
		return nil, fmt.Errorf("ftp.complete_regex: %w", err)
	}
	m.complete = re
	for _, sc := range cfg.FTP.Sections {
		if !sc.Active() {
			continue
		}
		r, err := buildRule(sc, global, now)
		if err != nil {
			return nil, err
		}
		m.sections = append(m.sections, section{cfg: sc, rule: r})
	}
	m.dialFn = func(ctx context.Context) (*ftp.Client, error) {
		f := cfg.FTP
		return ftp.Dial(ctx, ftp.Config{Host: f.Host, Port: f.Port, User: f.User, Password: f.Password,
			TLS: f.TLS, InsecureSkipVerify: f.InsecureSkipVerify, ProtectData: f.ProtectData,
			PassiveUseHost: f.PassiveUseHost, Timeout: time.Duration(f.TimeoutSec) * time.Second})
	}
	return m, nil
}

func buildRule(sc config.FTPSection, global []*regexp.Regexp, now time.Time) (Rule, error) {
	r := Rule{Exclude: append([]*regexp.Regexp{}, global...)}
	for _, f := range sc.Filters {
		pf, err := ParseFilter(f, now)
		if err != nil {
			return r, err
		}
		r.Allow = append(r.Allow, pf)
	}
	for _, e := range sc.Exclude {
		re, err := regexp.Compile(e)
		if err != nil {
			return r, fmt.Errorf("Exclude %q: %w", e, err)
		}
		r.Exclude = append(r.Exclude, re)
	}
	return r, nil
}

// CheckFilters prüft alle Filter einer Konfiguration (für die Oberfläche).
func CheckFilters(cfg *config.Config) error {
	var global []*regexp.Regexp
	for _, e := range cfg.FTP.Exclude {
		re, err := regexp.Compile(e)
		if err != nil {
			return fmt.Errorf("globaler Exclude %q: %w", e, err)
		}
		global = append(global, re)
	}
	for _, sc := range cfg.FTP.Sections {
		if _, err := buildRule(sc, global, time.Now()); err != nil {
			return fmt.Errorf("Section %s: %w", sc.Remote, err)
		}
	}
	return nil
}

// SectionMatch: Ergebnis des Filter-Tests für eine Section.
type SectionMatch struct {
	Remote  string
	Local   string
	Active  bool
	Match   bool
	Nuked   bool
	Problem string
}

// TestName prüft einen Release-Namen gegen alle Sections.
func TestName(cfg *config.Config, name string) []SectionMatch {
	var global []*regexp.Regexp
	for _, e := range cfg.FTP.Exclude {
		if re, err := regexp.Compile(e); err == nil {
			global = append(global, re)
		}
	}
	nuked := cfg.FTP.SkipNuked && (strings.HasPrefix(name, "[") || strings.HasPrefix(name, "("))
	var out []SectionMatch
	for _, sc := range cfg.FTP.Sections {
		sm := SectionMatch{Remote: sc.Remote, Local: sc.Local, Active: sc.Active(), Nuked: nuked}
		r, err := buildRule(sc, global, time.Now())
		if err != nil {
			sm.Problem = err.Error()
		} else {
			sm.Match = !nuked && r.Match(name)
		}
		out = append(out, sm)
	}
	return out
}

func (m *Manager) Store() *Store { return m.store }

// SiteCommand führt ein SITE-Kommando aus (z.B. INVITE für den IRC-Bot).
func (m *Manager) SiteCommand(ctx context.Context, cmd string) (string, error) {
	c, err := m.dialFn(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	return c.Site(cmd)
}

func (m *Manager) Status() (time.Time, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastPoll, m.lastErr
}

func (m *Manager) TriggerPoll() {
	select {
	case m.trigger <- struct{}{}:
	default:
	}
}

func (m *Manager) enqueue(id string) {
	m.mu.Lock()
	if m.queued[id] {
		m.mu.Unlock()
		return
	}
	m.queued[id] = true
	m.mu.Unlock()
	m.queue <- id
}

func (m *Manager) Run(ctx context.Context) {
	m.store.Recover()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case id := <-m.queue:
				m.mu.Lock()
				delete(m.queued, id)
				m.mu.Unlock()
				m.download(ctx, id)
			}
		}
	}()
	t := time.NewTicker(time.Duration(m.cfg.FTP.PollIntervalSec) * time.Second)
	defer t.Stop()
	polling := m.Polling()
	if polling {
		m.Poll(ctx)
	} else {
		m.log.Info("Site-Abfrage aus – Auslöser ist der IRC-Announce")
		m.resumeQueued()
	}
	for {
		if !polling {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.resumeQueued()
			case <-m.trigger:
				m.resumeQueued()
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.Poll(ctx)
		case <-m.trigger:
			m.Poll(ctx)
		}
	}
}

// Polling: Site wird regelmäßig abgefragt (ohne IRC immer).
func (m *Manager) Polling() bool { return m.cfg.FTP.Poll || !m.cfg.IRC.Enabled }

func (m *Manager) resumeQueued() {
	if m.cfg.DryRun {
		return
	}
	for _, d := range m.store.List() {
		if d.Status == Queued {
			m.enqueue(d.ID)
		}
	}
}

// sectionFor findet die FTP-Section zu einem Announce-Section-Namen (z.B. DOKU-DE-720p).
func (m *Manager) sectionFor(name string) (section, bool) {
	for _, s := range m.sections {
		if strings.EqualFold(path.Base(s.cfg.Remote), name) {
			return s, true
		}
	}
	return section{}, false
}

// AnnounceEntry: ein empfangener Announce und was daraus wurde (für die Oberfläche).
type AnnounceEntry struct {
	Time    time.Time
	Type    string
	Section string
	Release string
	From    string
	Result  string
	Hit     bool
}

func (m *Manager) note(e AnnounceEntry) {
	e.Time = time.Now()
	m.mu.Lock()
	m.journal = append(m.journal, e)
	if len(m.journal) > 200 {
		m.journal = m.journal[len(m.journal)-200:]
	}
	m.mu.Unlock()
}

// Announces liefert die letzten Einträge, neueste zuerst.
func (m *Manager) Announces() []AnnounceEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AnnounceEntry, len(m.journal))
	for i, e := range m.journal {
		out[len(m.journal)-1-i] = e
	}
	return out
}

// NoteRaw: Zeile, die nicht verarbeitet wurde (unbekanntes Format oder Absender).
func (m *Manager) NoteRaw(from, text, result string) {
	if len(text) > 160 {
		text = text[:160] + "…"
	}
	m.note(AnnounceEntry{Type: "?", From: from, Release: text, Result: result})
	m.log.Debug("IRC: "+result, "von", from, "text", text)
}

// Announce verarbeitet [NEU]/[KOMPLETT] aus dem IRC.
func (m *Manager) Announce(typ, secName, name string) {
	m.AnnounceFrom("", typ, secName, name)
}

// AnnounceFrom: wie Announce, mit Absender fürs Protokoll.
func (m *Manager) AnnounceFrom(from, typ, secName, name string) {
	e := AnnounceEntry{Type: typ, Section: secName, Release: name, From: from}
	defer func() {
		m.note(e)
		if e.Hit {
			m.log.Info("Announce", "typ", typ, "section", secName, "release", name, "ergebnis", e.Result)
		} else {
			m.log.Debug("Announce", "typ", typ, "section", secName, "release", name, "ergebnis", e.Result)
		}
	}()
	sec, ok := m.sectionFor(secName)
	if !ok {
		e.Result = "Section nicht eingerichtet"
		for _, s := range m.cfg.FTP.Sections {
			if strings.EqualFold(path.Base(s.Remote), secName) {
				e.Result = "Section ist ausgeschaltet"
			}
		}
		return
	}
	id := sec.cfg.Local + "/" + name
	d, known := m.store.Get(id)
	if !known {
		nuked := m.cfg.FTP.SkipNuked && (strings.HasPrefix(name, "[") || strings.HasPrefix(name, "("))
		if nuked {
			e.Result = "nuked/incomplete – übersprungen"
			return
		}
		if !sec.rule.Match(name) {
			e.Result = "Filter passt nicht"
			return
		}
		d = Download{ID: id, Local: sec.cfg.Local, Remote: path.Join(sec.cfg.Remote, name), Name: name,
			Status: Waiting, Note: "angekündigt, warte auf KOMPLETT", CreatedAt: time.Now()}
		m.store.Put(d)
	}
	e.Hit = true
	if typ != "complete" {
		e.Result = "Treffer – warte auf KOMPLETT"
		return
	}
	if d.Status != Waiting {
		e.Result = "Treffer – schon bekannt (" + string(d.Status) + ")"
		return
	}
	if m.cfg.DryRun {
		e.Result = "Treffer – Dry-Run, wird nicht geladen"
		m.store.Update(id, func(x *Download) {
			x.Status = DryRun
			x.Note = "DRY-RUN: würde jetzt geladen werden"
			x.FinishedAt = time.Now()
		})
		m.log.Info("[DRY-RUN] würde laden", "release", name)
		m.dryGate(id)
		return
	}
	m.store.Update(id, func(x *Download) { x.Status = Queued; x.Note = "KOMPLETT auf der Site" })
	e.Result = "Treffer – Download startet"
	m.enqueue(id)
}

// Poll liest alle Sections der Site und aktualisiert die Download-Liste.
func (m *Manager) Poll(ctx context.Context) {
	err := m.poll(ctx)
	m.mu.Lock()
	m.lastPoll = time.Now()
	if err != nil {
		m.lastErr = err.Error()
	} else {
		m.lastErr = ""
	}
	m.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		m.log.Warn("Poll fehlgeschlagen", "err", err)
	}
	// wartende Downloads (z.B. wegen Speicherplatz) erneut versuchen
	m.resumeQueued()
}

func (m *Manager) poll(ctx context.Context) error {
	c, err := m.dialFn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	for _, sec := range m.sections {
		entries, err := c.List(ctx, sec.cfg.Remote)
		if err != nil {
			return fmt.Errorf("%s: %w", sec.cfg.Remote, err)
		}
		present := map[string]bool{}
		var names []string
		for _, e := range entries {
			if e.IsDir {
				present[e.Name] = true
				names = append(names, e.Name)
			}
		}
		if !m.store.HasBaseline(sec.cfg.Remote) {
			if m.cfg.FTP.Backfill {
				m.store.SetBaseline(sec.cfg.Remote, nil)
			} else {
				m.store.SetBaseline(sec.cfg.Remote, names)
				m.log.Info("erster Start: vorhandene Releases werden übersprungen", "section", sec.cfg.Remote, "anzahl", len(names))
				continue
			}
		}
		m.store.PruneBaseline(sec.cfg.Remote, present)

		for _, name := range names {
			if m.store.InBaseline(sec.cfg.Remote, name) {
				continue
			}
			id := sec.cfg.Local + "/" + name
			d, known := m.store.Get(id)
			if known && d.Status != Waiting {
				continue
			}
			if !known {
				skipKey := sec.cfg.Remote + "/" + name
				m.mu.Lock()
				skip := m.skipped[skipKey]
				m.mu.Unlock()
				if skip {
					continue
				}
				nuked := m.cfg.FTP.SkipNuked && (strings.HasPrefix(name, "[") || strings.HasPrefix(name, "("))
				if nuked || !sec.rule.Match(name) {
					m.mu.Lock()
					m.skipped[skipKey] = true
					m.mu.Unlock()
					m.log.Debug("Filter passt nicht", "release", name)
					continue
				}
				// lokal schon vorhanden (z.B. manuell geladen)? Nicht doppelt laden.
				if m.existsLocal(sec.cfg.Local, name) {
					m.log.Debug("lokal schon vorhanden, übersprungen", "release", name)
					m.mu.Lock()
					m.skipped[skipKey] = true
					m.mu.Unlock()
					continue
				}
				d = Download{ID: id, Local: sec.cfg.Local, Remote: path.Join(sec.cfg.Remote, name), Name: name,
					Status: Waiting, Note: "wartet auf COMPLETE", CreatedAt: time.Now()}
				m.store.Put(d)
				m.log.Info("Treffer", "release", name, "section", sec.cfg.Local)
			}
			// komplett auf der Site?
			rel, err := c.List(ctx, d.Remote)
			if err != nil {
				if ftp.IsPermanent(err) {
					continue
				}
				return err
			}
			if marker, files := m.completeMarker(rel); marker != "" {
				if m.cfg.DryRun {
					m.store.Update(id, func(x *Download) {
						x.Status = DryRun
						x.Note = "DRY-RUN: würde geladen werden (" + marker + ")"
						x.Files = files
						x.FinishedAt = time.Now()
					})
					m.log.Info("[DRY-RUN] würde laden", "release", name, "section", sec.cfg.Local)
					m.dryGate(id)
					continue
				}
				m.store.Update(id, func(x *Download) {
					x.Status = Queued
					x.Note = marker
					if files > 0 {
						x.Files = files
					}
				})
				m.log.Info("komplett auf der Site", "release", name, "marker", marker)
				m.enqueue(id)
			}
		}
		// verschwundene wartende Releases (genuked/gelöscht)
		for _, d := range m.store.List() {
			if d.Status == Waiting && d.Local == sec.cfg.Local && strings.HasPrefix(d.Remote, sec.cfg.Remote+"/") && !present[d.Name] {
				m.store.Update(d.ID, func(x *Download) {
					x.Status = Failed
					x.Error = "Release nicht mehr auf der Site (genuked/gelöscht)"
					x.FinishedAt = time.Now()
				})
			}
		}
	}
	return nil
}

var filesRe = regexp.MustCompile(`(\d+)F\b`)

func (m *Manager) completeMarker(entries []ftp.Entry) (string, int) {
	for _, e := range entries {
		if e.IsDir && m.complete.MatchString(e.Name) {
			n := 0
			if mm := filesRe.FindStringSubmatch(e.Name); mm != nil {
				fmt.Sscanf(mm[1], "%d", &n)
			}
			return e.Name, n
		}
	}
	return "", 0
}

// ── Bestandsprüfung ──────────────────────────────────────────────────────────

// readNFO lädt die NFO(s) aus dem Release-Ordner (darin steht meist der IMDb-Link).
// Fehler sind nicht schlimm – dann wird ohne NFO geprüft.
func (m *Manager) readNFO(ctx context.Context, d Download) string {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	c, err := m.dialFn(ctx)
	if err != nil {
		m.log.Debug("NFO: keine Verbindung", "release", d.Name, "err", err)
		return ""
	}
	defer c.Close()
	entries, err := c.List(ctx, d.Remote)
	if err != nil {
		m.log.Debug("NFO: Release nicht lesbar", "release", d.Name, "err", err)
		return ""
	}
	var out strings.Builder
	for _, e := range entries {
		lower := strings.ToLower(e.Name)
		if e.IsDir || e.Size > 512<<10 || !(strings.HasSuffix(lower, ".nfo") || lower == ".imdb") {
			continue
		}
		var buf bytes.Buffer
		if _, err := c.Retr(ctx, path.Join(d.Remote, e.Name), 0, &buf); err != nil {
			m.log.Debug("NFO nicht ladbar", "datei", e.Name, "err", err)
			continue
		}
		out.Write(buf.Bytes())
		out.WriteByte('\n')
	}
	return out.String()
}

// dryGate zeigt im Dry-Run, wie der Bestand entscheiden würde (ohne etwas zu speichern).
func (m *Manager) dryGate(id string) {
	if m.gate == nil {
		return
	}
	go func() {
		d, ok := m.store.Get(id)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		load, overwrite, reason := m.gate.Check(ctx, d.Name, d.Local, m.readNFO(ctx, d), false)
		note := "DRY-RUN: würde laden – " + reason
		switch {
		case !load:
			note = "DRY-RUN: würde überspringen – " + reason
		case overwrite:
			note = "DRY-RUN: würde laden und ersetzen – " + reason
		}
		m.store.Update(id, func(x *Download) { x.Note = note })
		m.log.Info("[DRY-RUN] Bestand", "release", d.Name, "laden", load, "grund", reason)
	}()
}

// ── Download ─────────────────────────────────────────────────────────────────

type remoteFile struct {
	Rel  string // relativer Pfad, "/" als Trenner
	Size int64
}

func (m *Manager) isSkippedDir(name string) bool {
	if m.complete.MatchString(name) || strings.HasPrefix(name, "[") || strings.HasPrefix(name, "(") {
		return true
	}
	return m.skipDirs[strings.ToLower(name)]
}

func (m *Manager) listRecursive(ctx context.Context, c *ftp.Client, base, rel string, depth int, out *[]remoteFile) error {
	entries, err := c.List(ctx, path.Join(base, rel))
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := path.Join(rel, e.Name)
		if e.IsDir {
			if depth < 3 && !m.isSkippedDir(e.Name) {
				if err := m.listRecursive(ctx, c, base, p, depth+1, out); err != nil {
					return err
				}
			}
			continue
		}
		if m.isSkippedFile(e.Name) {
			continue
		}
		*out = append(*out, remoteFile{Rel: p, Size: e.Size})
	}
	return nil
}

// isSkippedFile: Dotfiles (.message, .imdb, .debug, .date …) und skip_files-Muster.
func (m *Manager) isSkippedFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	lower := strings.ToLower(name)
	for _, pat := range m.cfg.FTP.SkipFiles {
		if ok, _ := path.Match(strings.ToLower(pat), lower); ok {
			return true
		}
	}
	return false
}

func (m *Manager) download(ctx context.Context, id string) {
	d, ok := m.store.Get(id)
	if !ok || d.Status != Queued {
		return
	}
	jl := m.log.With("job", id)
	if m.gate != nil && d.Decision == "" {
		nfo := m.readNFO(ctx, d)
		if ctx.Err() != nil {
			return
		}
		load, overwrite, reason := m.gate.Check(ctx, d.Name, d.Local, nfo, true)
		if !load {
			jl.Info("übersprungen", "grund", reason)
			m.store.Update(id, func(x *Download) {
				x.Status = Skipped
				x.Decision = reason
				x.Note = reason
				x.FinishedAt = time.Now()
			})
			return
		}
		jl.Info("Bestand: wird geladen", "grund", reason, "überschreiben", overwrite)
		m.store.Update(id, func(x *Download) { x.Decision, x.Overwrite, x.Note = reason, overwrite, reason })
	}
	err := m.doDownload(ctx, jl, d)
	if ctx.Err() != nil {
		return // bleibt "downloading", wird nach Neustart fortgesetzt
	}
	if m.gate != nil {
		var space *errNoSpace
		if !errors.As(err, &space) {
			m.gate.Finished(d.Name, err == nil)
		}
	}
	var space *errNoSpace
	var inc *errIncomplete
	switch {
	case errors.As(err, &inc):
		m.store.Update(id, func(x *Download) {
			x.Status = Failed
			x.Error = err.Error()
			x.Note = ""
			x.SpeedBps = 0
			x.FinishedAt = time.Now()
		})
		m.notify.Error(fmt.Sprintf("Incomplete gelöscht: %s (%s)", d.Name, inc.problem))
	case errors.As(err, &space):
		m.store.Update(id, func(x *Download) { x.Status = Queued; x.Note = err.Error() })
		jl.Warn("wartet auf Speicherplatz", "err", err)
	case err != nil:
		jl.Error("Download fehlgeschlagen", "err", err)
		m.store.Update(id, func(x *Download) {
			x.Status = Failed
			x.Error = err.Error()
			x.SpeedBps = 0
			x.FinishedAt = time.Now()
		})
		m.notify.Error(fmt.Sprintf("Download %s: %v", d.Name, err))
	default:
		cur, _ := m.store.Get(id)
		if m.cfg.Process.Enabled {
			jl.Info("Download fertig, an Pipeline übergeben", "mb", cur.Total>>20)
		} else {
			jl.Info("Download fertig", "mb", cur.Total>>20, "ordner", cur.Note)
			m.notify.Success(fmt.Sprintf("Geladen: %s (%d MB)", d.Name, cur.Total>>20))
		}
	}
}

type errNoSpace struct{ need, free uint64 }

func (e *errNoSpace) Error() string {
	return fmt.Sprintf("zu wenig Speicher: %d GB nötig, %d GB frei", e.need>>30, e.free>>30)
}

// errGone: Release ist weder in der Section noch im Archiv (mehr) vorhanden bzw. leer.
var errGone = errors.New("keine Dateien im Release (auch nicht im Archiv)")

// listRelease listet den Release, bei Bedarf aus dem Archiv (/_ARCHIVE/<SECTION>/<Release>).
// Ins Archiv wird geschaut, wenn der Ordner in der Section fehlt ODER leer ist – nach dem
// Verschieben bleibt dort oft ein leerer Ordner oder nur der Zipscript-Tag zurück.
func (m *Manager) listRelease(ctx context.Context, jl *slog.Logger, d *Download) ([]remoteFile, error) {
	c, err := m.dialFn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var files []remoteFile
	err = m.listRecursive(ctx, c, d.Remote, "", 0, &files)
	missing := (err != nil && ftp.IsPermanent(err)) || (err == nil && len(files) == 0)
	if missing && m.cfg.FTP.ArchiveRoot != "" {
		sec := path.Base(path.Dir(d.Remote))
		alt := path.Join(m.cfg.FTP.ArchiveRoot, sec, d.Name)
		if alt != d.Remote {
			var afiles []remoteFile
			if aerr := m.listRecursive(ctx, c, alt, "", 0, &afiles); aerr == nil && len(afiles) > 0 {
				jl.Info("nicht (mehr) in der Section – lade aus dem Archiv", "pfad", alt)
				d.Remote = alt
				m.store.Update(d.ID, func(x *Download) { x.Remote = alt })
				return afiles, nil
			} else if aerr != nil && !ftp.IsPermanent(aerr) {
				return nil, aerr // Netzwerkfehler: später nochmal
			}
		}
	}
	if err != nil {
		if ftp.IsPermanent(err) {
			return nil, fmt.Errorf("Release nicht lesbar (auch nicht im Archiv): %w", errGone)
		}
		return nil, err
	}
	if len(files) == 0 {
		return nil, errGone
	}
	return files, nil
}

// errIncomplete: nach allen Versuchen unvollständig, lokaler Ordner gelöscht.
type errIncomplete struct {
	tries   int
	problem string
}

func (e *errIncomplete) Error() string {
	return fmt.Sprintf("Incomplete nach %d Versuchen – Ordner gelöscht (%s)", e.tries, e.problem)
}

// doDownload lädt den Release, bis die SFV zu 100 % stimmt. Fehlerhafte Dateien werden
// gelöscht und neu geladen, fehlende nachgeladen – bis zu ftp.max_attempts Versuche.
// Danach wird der lokale Ordner gelöscht.
func (m *Manager) doDownload(ctx context.Context, jl *slog.Logger, d Download) error {
	localDir := filepath.Join(m.cfg.WatchRoot, d.Local, d.Name)
	max := m.cfg.FTP.MaxAttempts
	if max < 1 {
		max = 1
	}
	delay := time.Duration(m.cfg.FTP.RetryDelaySec) * time.Second
	problem := ""
	m.store.Update(d.ID, func(x *Download) { x.Attempts++; x.StartedAt = time.Now(); x.Error = "" })

	for try := 1; try <= max; try++ {
		if try > 1 {
			wait := delay
			if try == 2 && wait > 5*time.Second {
				wait = 5 * time.Second
			}
			m.store.Update(d.ID, func(x *Download) {
				x.Status = Downloading
				x.Note = fmt.Sprintf("Versuch %d/%d – %s", try, max, problem)
				x.SpeedBps = 0
			})
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		files, err := m.listRelease(ctx, jl, &d)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errGone) && try >= 3 {
				return err // weder in der Section noch im Archiv – kein Grund 50x zu versuchen
			}
			problem = err.Error()
			jl.Warn("Listen fehlgeschlagen", "versuch", try, "err", err)
			continue
		}
		var total, have int64
		for _, f := range files {
			total += f.Size
			if st, err := os.Stat(filepath.Join(localDir, filepath.FromSlash(f.Rel))); err == nil && st.Size() <= f.Size {
				have += st.Size()
			}
		}
		if err := os.MkdirAll(localDir, 0o777); err != nil {
			return err
		}
		if free, ok := freeBytes(localDir); ok {
			need := uint64(2*total-have) + uint64(m.cfg.FTP.MinFreeGB)<<30
			if free < need {
				return &errNoSpace{need: need, free: free}
			}
		}
		m.store.Update(d.ID, func(x *Download) {
			x.Status = Downloading
			x.Total, x.Bytes, x.Files, x.FilesDone = total, have, len(files), 0
		})
		if try == 1 {
			jl.Info("Download startet", "dateien", len(files), "mb", total>>20)
		}
		if err := m.fetchFiles(ctx, jl, d.ID, d.Remote, localDir, files); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if ftp.IsPermanent(err) && !ftp.IsUnretrievable(err) && strings.Contains(err.Error(), "Login") {
				return err
			}
			if ftp.IsPermanent(err) && try >= 3 {
				return err // z.B. 553 Rechte/Credits – wird durch Wiederholen nicht besser
			}
			problem = err.Error()
			jl.Warn("Download-Fehler", "versuch", try, "err", err)
			continue
		}

		m.store.Update(d.ID, func(x *Download) { x.Status = Verifying; x.SpeedBps = 0 })
		bad, checked, verr := sfv.Verify(localDir)
		if verr == nil && len(bad) == 0 {
			jl.Debug("SFV ok", "geprüft", checked, "versuche", try)
			note, err := m.finish(localDir, d, len(files))
			if err != nil {
				return err
			}
			m.store.Update(d.ID, func(x *Download) {
				x.Status = Done
				x.Bytes = x.Total
				x.FilesDone = x.Files
				x.SpeedBps = 0
				x.Note = note
				x.FinishedAt = time.Now()
			})
			return nil
		}
		if verr != nil {
			problem = verr.Error()
		} else {
			problem = fmt.Sprintf("CRC-Fehler: %s", sfv.FmtBad(localDir, bad))
			for _, b := range bad {
				_ = os.Remove(b) // neu laden
			}
		}
		jl.Warn("Release nicht vollständig, lade nach", "versuch", try, "von", max, "grund", problem)
	}

	jl.Error("Incomplete – lösche Ordner", "versuche", max, "grund", problem)
	_ = os.RemoveAll(localDir)
	return &errIncomplete{tries: max, problem: problem}
}

// Repair: die Verarbeitung hat fehlerhafte/fehlende Dateien gefunden – nachladen lassen.
func (m *Manager) Repair(local, name string) error {
	id := local + "/" + name
	d, ok := m.store.Get(id)
	if !ok {
		return errors.New("nicht über FTP geladen")
	}
	if m.cfg.DryRun {
		return errors.New("Dry-Run")
	}
	if d.Repairs >= 3 {
		return fmt.Errorf("schon %d-mal repariert", d.Repairs)
	}
	switch d.Status {
	case Queued, Downloading, Verifying:
		return nil
	}
	m.store.Update(id, func(x *Download) {
		x.Status = Queued
		x.Note = "Reparatur: Verarbeitung fand fehlerhafte Dateien"
		x.Error = ""
		x.Repairs++
	})
	m.enqueue(id)
	return nil
}

// fetchFiles lädt Dateien mit cfg.FTP.Connections parallelen Verbindungen.
func (m *Manager) fetchFiles(ctx context.Context, jl *slog.Logger, id, remote, localDir string, files []remoteFile) error {
	conns := m.cfg.FTP.Connections
	if conns > len(files) {
		conns = len(files)
	}
	if lim := int(m.simLimit.Load()); lim > 0 && conns > lim {
		conns = lim // früher schon ans Site-Limit gestoßen
	}
	var done atomic.Int64
	var bytes atomic.Int64
	var mu sync.Mutex
	var firstErr error

	// Startwert: bereits vorhandene Bytes
	cur, _ := m.store.Get(id)
	bytes.Store(cur.Bytes)
	start := time.Now()
	startBytes := cur.Bytes

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopProgress := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopProgress:
				return
			case <-t.C:
				b := bytes.Load()
				el := time.Since(start).Seconds()
				m.store.Progress(id, func(x *Download) {
					x.Bytes = b
					x.FilesDone = int(done.Load())
					if el > 0 {
						x.SpeedBps = int64(float64(b-startBytes) / el)
					}
				})
			}
		}
	}()

	// Warteschlange statt Kanal: Dateien, die am Site-Limit scheitern, kommen zurück.
	queue := append([]remoteFile(nil), files...)
	next := func() (remoteFile, bool) {
		mu.Lock()
		defer mu.Unlock()
		if len(queue) == 0 || ctx.Err() != nil {
			return remoteFile{}, false
		}
		f := queue[0]
		queue = queue[1:]
		return f, true
	}
	requeue := func(f remoteFile) {
		mu.Lock()
		queue = append([]remoteFile{f}, queue...)
		mu.Unlock()
	}
	var active atomic.Int32
	active.Store(int32(conns))
	busyWaits := 0

	var wg sync.WaitGroup
	for i := 0; i < conns; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer active.Add(-1)
			var c *ftp.Client
			defer func() {
				if c != nil {
					c.Close()
				}
			}()
			for {
				f, ok := next()
				if !ok {
					return
				}
				err := m.fetchOne(ctx, &c, remote, localDir, f, &bytes)
				var be *busyErr
				if errors.As(err, &be) {
					requeue(f)
					// mehrere Verbindungen: diese hier aufgeben, die anderen laden weiter
					if n := active.Load(); n > 1 && active.CompareAndSwap(n, n-1) {
						active.Add(1) // defer zieht gleich wieder ab
						m.simLimit.Store(n - 1)
						jl.Warn("Site-Limit erreicht – weniger parallele Verbindungen", "verbindungen", n-1, "antwort", be.msg)
						return
					}
					mu.Lock()
					busyWaits++
					waits := busyWaits
					mu.Unlock()
					if waits > 20 {
						mu.Lock()
						if firstErr == nil {
							firstErr = fmt.Errorf("%s: %w", f.Rel, err)
						}
						mu.Unlock()
						cancel()
						return
					}
					wait := time.Duration(min(waits, 4)) * busyWait
					jl.Warn("Site-Limit erreicht – warte", "sekunden", int(wait.Seconds()), "antwort", be.msg)
					m.store.Update(id, func(x *Download) { x.Note = "Site-Limit – warte: " + be.msg })
					select {
					case <-ctx.Done():
						return
					case <-time.After(wait):
					}
					continue
				}
				if errors.Is(err, errUnretrievable) {
					jl.Info("übersprungen – Datei auf der Site als unretrievable markiert", "datei", f.Rel, "antwort", err)
					bytes.Add(f.Size) // Fortschritt trotzdem vollständig
					done.Add(1)
					continue
				}
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("%s: %w", f.Rel, err)
					}
					mu.Unlock()
					cancel()
					return
				}
				done.Add(1)
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	if firstErr == nil && ctx.Err() == nil && len(queue) > 0 {
		firstErr = fmt.Errorf("%d Dateien nicht geladen", len(queue))
	}
	mu.Unlock()
	close(stopProgress)
	m.store.Update(id, func(x *Download) { x.Bytes = bytes.Load(); x.FilesDone = int(done.Load()) })
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

// fetchOne lädt eine Datei (mit Fortsetzung) und versucht es bei Netzwerkfehlern bis zu 4-mal.
func (m *Manager) fetchOne(ctx context.Context, cp **ftp.Client, remote, localDir string, f remoteFile, total *atomic.Int64) error {
	local := filepath.Join(localDir, filepath.FromSlash(f.Rel))
	if err := os.MkdirAll(filepath.Dir(local), 0o777); err != nil {
		return err
	}
	var lastErr error
	for try := 0; try < 4; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try*5) * time.Second):
			}
		}
		if *cp == nil {
			c, err := m.dialFn(ctx)
			if err != nil {
				lastErr = err
				if ftp.IsBusy(err) {
					return &busyErr{msg: err.Error()}
				}
				if ftp.IsPermanent(err) {
					return err
				}
				continue
			}
			*cp = c
		}
		var offset int64
		if st, err := os.Stat(local); err == nil {
			switch {
			case st.Size() == f.Size:
				return nil // schon vollständig (z.B. nach Neustart)
			case st.Size() < f.Size:
				offset = st.Size()
			default: // größer als auf der Site: neu laden (wurde beim Start nicht mitgezählt)
				_ = os.Remove(local)
			}
		}
		out, err := os.OpenFile(local, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
		if err != nil {
			return err
		}
		w := &countWriter{w: out, n: total}
		_, err = (*cp).Retr(ctx, path.Join(remote, f.Rel), offset, w)
		cerr := out.Close()
		if ftp.IsUnretrievable(err) {
			if st, serr := os.Stat(local); serr == nil && st.Size() == 0 {
				_ = os.Remove(local)
			}
			return &unretrievableErr{msg: err.Error()}
		}
		if ftp.IsBusy(err) {
			if st, serr := os.Stat(local); serr == nil && st.Size() == 0 {
				_ = os.Remove(local)
			}
			(*cp).Close() // Slot auf der Site sofort freigeben
			*cp = nil
			return &busyErr{msg: err.Error()}
		}
		if err == nil {
			err = cerr
		}
		if err == nil {
			if st, serr := os.Stat(local); serr == nil && st.Size() != f.Size {
				err = fmt.Errorf("Größe %d statt %d", st.Size(), f.Size)
				_ = os.Remove(local)
				total.Add(-st.Size())
			}
		}
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
		if ftp.IsPermanent(err) {
			return err
		}
		(*cp).Close()
		*cp = nil
	}
	return lastErr
}

var errUnretrievable = errors.New("von der Site gesperrt (unretrievable)")

// busyWait: Grundwartezeit am Site-Limit (wächst bis 4x). Variable für Tests.
var busyWait = 15 * time.Second

// busyErr: Site-Limit (gleichzeitige Downloads/Logins) – kein Fehler des Releases.
// Absichtlich ohne *ftp.Error darin, damit er nicht als dauerhafter 5xx-Fehler zählt.
type busyErr struct{ msg string }

func (e *busyErr) Error() string { return "Site-Limit: " + e.msg }

// unretrievableErr trägt die Original-Antwort der Site mit.
type unretrievableErr struct{ msg string }

func (e *unretrievableErr) Error() string { return errUnretrievable.Error() + ": " + e.msg }
func (e *unretrievableErr) Unwrap() error { return errUnretrievable }

type countWriter struct {
	w interface{ Write([]byte) (int, error) }
	n *atomic.Int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	return n, err
}

// Retry setzt einen fehlgeschlagenen Download zurück.
func (m *Manager) Retry(id string) error {
	d, ok := m.store.Get(id)
	if !ok {
		return errors.New("Download unbekannt")
	}
	if d.Status == Downloading || d.Status == Verifying || d.Status == Queued {
		return errors.New("läuft bereits")
	}
	if m.cfg.DryRun {
		return errors.New("im DRY-RUN wird nichts geladen")
	}
	m.store.Update(id, func(x *Download) { x.Status = Queued; x.Error = ""; x.Note = "Retry" })
	m.enqueue(id)
	return nil
}

func (m *Manager) Forget(id string) error {
	d, ok := m.store.Get(id)
	if !ok {
		return nil
	}
	if d.Status == Downloading || d.Status == Verifying {
		return errors.New("läuft – erst nach Ende entfernbar")
	}
	m.store.Delete(id)
	return nil
}

// existsLocal: Release liegt schon im Download- oder Fertig-Ordner (z. B. manuell geladen).
func (m *Manager) existsLocal(local, name string) bool {
	for _, root := range []string{m.cfg.WatchRoot, m.cfg.DoneRoot} {
		if root == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, local, name)); err == nil {
			return true
		}
	}
	return false
}

// finish schließt einen vollständigen Download ab. Mit Modul „Verarbeitung“ wird der
// Complete-Marker angelegt (ab da übernimmt die Pipeline). Ohne Verarbeitung wird der
// Release nach done_root verschoben (falls gesetzt). Liefert den Text für die Übersicht.
func (m *Manager) finish(localDir string, d Download, files int) (string, error) {
	if m.cfg.Process.Enabled {
		marker := fmt.Sprintf("%s %dF]", m.cfg.CompleteMarker, files)
		if err := os.MkdirAll(filepath.Join(localDir, marker), 0o777); err != nil {
			return "", err
		}
		return "an Verarbeitung übergeben", nil
	}
	root := m.cfg.DoneRoot
	if root == "" {
		return localDir, nil
	}
	dst := filepath.Join(root, d.Local, d.Name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return "", err
	}
	if _, err := os.Stat(dst); err == nil {
		if !d.Overwrite {
			return "", fmt.Errorf("Ziel existiert bereits: %s", dst)
		}
		if err := os.RemoveAll(dst); err != nil {
			return "", err
		}
	}
	if err := moveDir(localDir, dst); err != nil {
		return "", fmt.Errorf("verschieben nach %s: %w", dst, err)
	}
	return dst, nil
}

// moveDir: rename, bei anderem Dateisystem kopieren (mit Größenprüfung) und danach löschen.
func moveDir(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	return copyTree(src, dst)
}

// copyTree kopiert src nach dst (über dst.mwpartial) und löscht danach src.
func copyTree(src, dst string) error {
	tmp := dst + ".mwpartial"
	_ = os.RemoveAll(tmp)
	err := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(tmp, rel)
		if fi.IsDir() {
			return os.MkdirAll(t, 0o777)
		}
		return copyFile(p, t, fi)
	})
	if err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

func copyFile(src, dst string, fi os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fi.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if st, err := os.Stat(dst); err != nil || st.Size() != fi.Size() {
		return fmt.Errorf("Größe stimmt nach dem Kopieren nicht: %s", dst)
	}
	return nil
}
