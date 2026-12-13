// Package pipeline verarbeitet einen fertig übertragenen Release:
// Subs → Entpacken → Aufräumen → Encode → Filebot → Transfer → Abschluss.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"media-watcher/internal/classify"
	"media-watcher/internal/config"
	"media-watcher/internal/notify"
	"media-watcher/internal/sfv"
	"media-watcher/internal/state"
)

type logger = *slog.Logger

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func baseName(p string) string { return filepath.Base(p) }
func extOf(p string) string    { return filepath.Ext(p) }

// Repairer lädt fehlerhafte/fehlende Dateien eines Releases nach (FTP-Download).
type Repairer interface {
	Repair(local, name string) error
}

// OverwriteHint: der Download weiß, ob ein Release ein Upgrade/REPACK ist – dann
// ersetzt der Transfer vorhandene Zieldateien (nur die beste Version bleibt).
type OverwriteHint interface {
	WantsOverwrite(local, name string) bool
}

var errHandedBack = errors.New("an Download zurückgegeben")

// SetRepairer verbindet die Verarbeitung mit dem Download.
func (p *Pipeline) SetRepairer(r Repairer) { p.repair = r }

type Pipeline struct {
	repair Repairer
	cfg    *config.Config
	store  *state.Store
	log    *slog.Logger
	notify *notify.Notifier
	encSem chan struct{}
}

func New(cfg *config.Config, store *state.Store, log *slog.Logger, n *notify.Notifier) *Pipeline {
	return &Pipeline{cfg: cfg, store: store, log: log, notify: n, encSem: make(chan struct{}, cfg.EncodeWorkers)}
}

var tokenSplit = regexp.MustCompile(`[._\- ]+`)

// ignored prüft Release-Namen tokenweise (kein Teilstring-Treffer mehr wie im alten Script).
func (p *Pipeline) ignored(name string) bool {
	for _, tok := range tokenSplit.Split(strings.ToLower(name), -1) {
		for _, kw := range p.cfg.IgnoreKeywords {
			if tok == strings.ToLower(kw) {
				return true
			}
		}
	}
	return false
}

// ResolveProfile bestimmt Art und Profil eines Releases.
func ResolveProfile(cfg *config.Config, section, name string) (classify.Kind, string) {
	secProfile := cfg.Sections[section]
	hints := classify.Hints{
		Docu: strings.HasPrefix(secProfile, "docu"),
		UHD:  secProfile == "movie4k",
	}
	res := classify.Detect(name, hints)
	if cfg.Classify.Enabled && cfg.Classify.Override {
		if prof, ok := cfg.Classify.KindProfiles[string(res.Kind)]; ok && prof != "" {
			return res.Kind, prof
		}
	}
	return res.Kind, secProfile
}

// Process verarbeitet einen Job. Wird der Kontext abgebrochen (Container-Stopp),
// bleibt der Job "running" und wird beim nächsten Start fortgesetzt.
func (p *Pipeline) Process(ctx context.Context, id string) {
	job, ok := p.store.Get(id)
	if !ok {
		return
	}
	jl := p.log.With("job", id)

	if p.ignored(job.Name) {
		jl.Info("ignoriert (ignore_keywords)")
		p.store.Update(id, func(j *state.Job) { j.Status = state.Ignored; j.Step = ""; j.FinishedAt = time.Now() })
		return
	}

	kind, profName := ResolveProfile(p.cfg, job.Section, job.Name)
	prof := p.cfg.Profiles[profName]
	p.store.Update(id, func(j *state.Job) {
		j.Status = state.Running
		j.Kind = string(kind)
		j.Profile = profName
		j.Error = ""
		j.Warning = ""
		j.Attempts++
		j.StartedAt = time.Now()
	})
	jl.Info("Verarbeitung startet", "art", kind, "profil", profName, "ziel", prof.Dest)

	if p.cfg.DryRun {
		p.dryRun(jl, job, prof)
		return
	}

	if h, ok := p.repair.(OverwriteHint); ok && h.WantsOverwrite(job.Section, job.Name) {
		jl.Info("Upgrade/REPACK – vorhandene Dateien im Ziel werden ersetzt")
		job.Overwrite = true
	}
	results, warn, err := p.run(ctx, jl, job, prof)
	if ctx.Err() != nil {
		jl.Warn("abgebrochen – wird beim nächsten Start fortgesetzt")
		return
	}
	if errors.Is(err, errHandedBack) {
		jl.Warn("fehlerhafte Dateien – zum Nachladen an den Download zurückgegeben")
		p.store.Delete(id)
		return
	}
	if err != nil {
		jl.Error("fehlgeschlagen", "err", err)
		p.store.Update(id, func(j *state.Job) {
			j.Status = state.Failed
			j.Error = err.Error()
			j.FinishedAt = time.Now()
		})
		p.notify.Error(fmt.Sprintf("%s: %v", job.Name, err))
		return
	}
	jl.Info("fertig", "ziele", strings.Join(results, ", "))
	p.store.Update(id, func(j *state.Job) {
		j.Status = state.Done
		j.Step = ""
		j.Overwrite = false
		j.Warning = warn
		j.Result = results
		j.FinishedAt = time.Now()
	})
	p.notify.Success(fmt.Sprintf("%s → %s", job.Name, strings.Join(results, ", ")))
}

func (p *Pipeline) step(id, name string) {
	p.store.Update(id, func(j *state.Job) { j.Step = name })
}

func (p *Pipeline) run(ctx context.Context, jl logger, job state.Job, prof config.Profile) ([]string, string, error) {
	dir := job.Dir
	if _, err := os.Stat(dir); err != nil {
		return nil, "", fmt.Errorf("Release-Ordner fehlt: %w", err)
	}

	out := filepath.Join(p.cfg.WorkDir, safeName(job.Section+"__"+job.Name))

	// Fortsetzung: Filebot ist schon gelaufen (z.B. Transfer scheiterte an Konflikt
	// oder Netzwerk) – dann direkt zum Transfer.
	videos, _ := findVideos(dir)
	resume := len(videos) == 0 && hasFiles(out)
	if resume {
		jl.Info("setze nach Filebot fort (Dateien im Arbeitsordner)")
	}

	if !resume {
		// 0. Vollständig? Nichts anfassen, solange die SFV nicht 100 % stimmt.
		p.step(job.ID, "CRC-Prüfung")
		bad, _, verr := sfv.Verify(dir)
		if verr != nil || len(bad) > 0 {
			problem := ""
			if verr != nil {
				problem = verr.Error()
			} else {
				problem = fmt.Sprintf("Release unvollständig/fehlerhaft (%d Dateien): %s", len(bad), sfv.FmtBad(dir, bad))
			}
			if p.repair != nil {
				for _, b := range bad {
					_ = os.Remove(b)
				}
				_ = os.RemoveAll(filepath.Join(dir, job.Marker))
				if rerr := p.repair.Repair(job.Section, job.Name); rerr == nil {
					jl.Warn(problem)
					return nil, "", errHandedBack
				} else {
					problem += " – Nachladen nicht möglich: " + rerr.Error()
				}
			}
			return nil, "", errors.New(problem)
		}

		// 1. Subs
		p.step(job.ID, "Untertitel")
		if err := p.unpackSubs(ctx, jl, dir, job.Name); err != nil {
			return nil, "", fmt.Errorf("Untertitel: %w", err)
		}

		// 2. Entpacken
		p.step(job.ID, "Entpacken")
		if err := p.unpackMain(ctx, jl, dir); err != nil {
			return nil, "", fmt.Errorf("Entpacken: %w", err)
		}

		// 3. Aufräumen (erst NACH erfolgreichem Entpacken)
		p.step(job.ID, "Aufräumen")
		p.cleanup(jl, dir, job.Marker, job.Name)
	}

	// 4. Encode
	if !resume && prof.Encode.Mode != config.EncodeNever {
		p.step(job.ID, "wartet auf Encoder")
		select {
		case p.encSem <- struct{}{}:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
		p.step(job.ID, "Encode")
		err := p.encodeAll(ctx, jl, dir, prof.Encode)
		<-p.encSem
		if err != nil {
			return nil, "", fmt.Errorf("Encode: %w", err)
		}
	}

	// 5. Filebot – Abgleich über den Release-Namen
	if !resume {
		p.renameToRelease(jl, dir, job.Name)
	}
	p.step(job.ID, "Filebot")
	if err := p.filebot(ctx, jl, dir, out, prof); err != nil {
		return nil, "", fmt.Errorf("Filebot: %w", err)
	}

	// 6. Transfer
	p.step(job.ID, "Transfer")
	results, err := p.transfer(jl, out, prof.Dest, p.cfg.Transfer.Conflict == "overwrite" || job.Overwrite)
	if err != nil {
		return results, "", fmt.Errorf("Transfer: %w", err)
	}
	_ = os.RemoveAll(out)

	// 7. Abschluss: Marker + leeren Release-Ordner entfernen
	p.step(job.ID, "Abschluss")
	var warn string
	_ = os.RemoveAll(filepath.Join(dir, job.Marker))
	removeEmptyDirs(dir, nil)
	if rest := listNames(dir); len(rest) > 0 {
		warn = "Release-Ordner nicht leer: " + strings.Join(rest, ", ")
		jl.Warn(warn)
	} else {
		_ = os.Remove(dir)
	}
	return results, warn, nil
}

// ── Untertitel ───────────────────────────────────────────────────────────────

func findSubsDir(dir string) string {
	for _, n := range listNames(dir) {
		if strings.EqualFold(n, "subs") {
			if fi, err := os.Stat(filepath.Join(dir, n)); err == nil && fi.IsDir() {
				return filepath.Join(dir, n)
			}
		}
	}
	return ""
}

// unpackSubs entpackt Subs/*.rar (auch verschachtelte Archive) und verschiebt nur die
// Forced-Untertitel in den gewünschten Sprachen in den Hauptordner. Subs/ selbst wird
// danach beim Aufräumen gelöscht.
func (p *Pipeline) unpackSubs(ctx context.Context, jl logger, dir, release string) error {
	sd := findSubsDir(dir)
	// Untertitel-Archive im Hauptordner gehören auch hierher
	for _, n := range listNames(dir) {
		if subArchiveRe.MatchString(n) {
			if sd == "" {
				sd = filepath.Join(dir, "Subs")
				if err := os.MkdirAll(sd, 0o777); err != nil {
					return err
				}
			}
			h := filepath.Join(dir, n)
			if err := p.extract(ctx, h, sd); err != nil {
				return fmt.Errorf("%s: %w", n, err)
			}
			jl.Debug("Untertitel-Archiv entpackt", "archiv", n)
		}
	}
	if sd == "" {
		return nil
	}
	done := map[string]bool{}
	for round := 0; round < 3; round++ { // Archive in Archiven
		var heads []string
		_ = filepath.WalkDir(sd, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && !done[path] {
				h, _ := rarHeads(path)
				heads = append(heads, h...)
			}
			return nil
		})
		var todo []string
		for _, h := range heads {
			if !done[h] {
				todo = append(todo, h)
			}
		}
		if len(todo) == 0 {
			break
		}
		for _, h := range todo {
			done[h] = true
			if err := p.extract(ctx, h, filepath.Dir(h)); err != nil {
				return err
			}
		}
	}
	kept := 0
	err := filepath.WalkDir(sd, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !subExts[strings.ToLower(filepath.Ext(d.Name()))] {
			return err
		}
		if !p.wantSub(d.Name(), release) {
			return nil
		}
		dst := filepath.Join(dir, d.Name())
		if _, err := os.Stat(dst); err == nil {
			dst = filepath.Join(dir, strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))+fmt.Sprintf(".%d", kept)+filepath.Ext(d.Name()))
		}
		jl.Debug("Forced-Untertitel übernommen", "file", d.Name())
		kept++
		return os.Rename(path, dst)
	})
	if err == nil && kept == 0 {
		jl.Debug("keine passenden Forced-Untertitel in Subs/")
	}
	return err
}

var subTokenRe = regexp.MustCompile(`[._\-\s()\[\]]+`)

// Sprachkürzel, an denen man fremdsprachige Untertitel erkennt
var foreignLangs = map[string]bool{"eng": true, "en": true, "english": true, "fra": true, "fre": true, "fr": true,
	"french": true, "ita": true, "it": true, "italian": true, "spa": true, "es": true, "spanish": true, "dan": true,
	"da": true, "danish": true, "dut": true, "nld": true, "nl": true, "dutch": true, "fin": true, "fi": true,
	"finnish": true, "nor": true, "no": true, "norwegian": true, "swe": true, "sv": true, "swedish": true,
	"pol": true, "pl": true, "polish": true, "por": true, "pt": true, "portuguese": true, "rus": true, "ru": true,
	"russian": true, "tur": true, "tr": true, "turkish": true, "cze": true, "ces": true, "cs": true, "hun": true,
	"hu": true, "gre": true, "ell": true, "el": true, "jpn": true, "ja": true, "kor": true, "ko": true, "chi": true,
	"zho": true, "zh": true, "ara": true, "ar": true, "heb": true, "he": true, "rum": true, "ron": true, "ro": true,
	"bul": true, "bg": true, "hrv": true, "hr": true, "slv": true, "sl": true, "srp": true, "ice": true, "isl": true,
	"est": true, "lav": true, "lit": true, "ukr": true, "tha": true, "vie": true, "ind": true, "may": true, "hin": true}

// wantSub: Forced (falls verlangt) und deutsch. Deutsch heißt: eines der Sprachkürzel
// als eigener Namensteil – oder (untagged_is_de) gar kein Sprachkürzel.
// Der Release-Name wird vorher entfernt, sonst passt "GERMAN" aus dem Release immer.
func (p *Pipeline) wantSub(name, release string) bool {
	n := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
	n = strings.ReplaceAll(n, strings.ToLower(release), " ")
	forced, de, foreign := false, false, false
	for _, t := range subTokenRe.Split(n, -1) {
		switch {
		case t == "forced" || t == "forc":
			forced = true
		case foreignLangs[t]:
			foreign = true
		}
		for _, l := range p.cfg.Subs.Langs {
			if t == strings.ToLower(l) {
				de = true
			}
		}
	}
	if !de && !foreign && p.cfg.Subs.UntaggedIsDE {
		de = true
	}
	return de && (forced || !p.cfg.Subs.ForcedOnly)
}

// isSubArchive: Untertitel-Archiv im Hauptordner (z.B. "film-subs.rar").
var subArchiveRe = regexp.MustCompile(`(?i)[._\-](subs?|subpack|subtitles?)(\.part0*1)?\.rar$`)

// ── Entpacken ────────────────────────────────────────────────────────────────

func (p *Pipeline) extract(ctx context.Context, archive, dest string) error {
	tool := p.cfg.Tools.Extractor
	var args []string
	if strings.Contains(strings.ToLower(filepath.Base(tool)), "unar") && !strings.Contains(strings.ToLower(filepath.Base(tool)), "unrar") {
		args = []string{"-quiet", "-force-overwrite", "-no-directory", "-output-directory", dest, archive}
	} else {
		args = []string{"x", "-o+", "-idq", "-y", archive, dest + string(os.PathSeparator)}
	}
	_, err := runCmd(ctx, p.log, dest, tool, args...)
	return err
}

// unpackMain entpackt alle Archive im Release-Ordner und in Unterordnern wie CD1/CD2.
// Fehler sind hart: es wird nichts gelöscht, der Job landet auf "failed".
func (p *Pipeline) unpackMain(ctx context.Context, jl logger, dir string) error {
	dirs := []string{dir}
	for _, n := range listNames(dir) {
		ln := strings.ToLower(n)
		full := filepath.Join(dir, n)
		if fi, err := os.Stat(full); err == nil && fi.IsDir() && ln != "subs" && ln != "sample" && ln != "proof" && !isMarker(n, p.cfg.CompleteMarker) {
			dirs = append(dirs, full)
		}
	}
	count := 0
	for _, d := range dirs {
		heads, err := rarHeads(d)
		if err != nil {
			return err
		}
		for _, h := range heads {
			if subArchiveRe.MatchString(baseName(h)) {
				continue // Untertitel, schon erledigt
			}
			jl.Info("entpacke", "archiv", baseName(h))
			if err := p.extract(ctx, h, dir); err != nil {
				return err
			}
			count++
		}
	}
	videos, _ := findVideos(dir)
	if len(videos) == 0 {
		if count == 0 {
			return errors.New("weder Archive noch Videodateien gefunden")
		}
		return errors.New("nach dem Entpacken keine Videodatei gefunden")
	}
	return nil
}

// ── Aufräumen ────────────────────────────────────────────────────────────────

// cleanup lässt nur Videos und Untertitel im Hauptordner übrig (plus Marker).
// Videos aus Unterordnern (Archiv mit Ordner) werden vorher nach oben geholt.
func (p *Pipeline) cleanup(jl logger, dir, marker, release string) {
	videos, _ := findVideos(dir)
	for _, v := range videos {
		if filepath.Dir(v) != dir {
			dst := filepath.Join(dir, filepath.Base(v))
			if _, err := os.Stat(dst); os.IsNotExist(err) {
				_ = os.Rename(v, dst)
			}
		}
	}
	removed := 0
	for _, n := range listNames(dir) {
		full := filepath.Join(dir, n)
		fi, err := os.Lstat(full)
		if err != nil {
			continue
		}
		if fi.IsDir() {
			if isMarker(n, marker) {
				continue
			}
		} else if !strings.HasPrefix(n, ".") && fi.Size() > 0 &&
			(isVideo(n) && !strings.HasSuffix(n, encodeTmpSuffix) ||
				subExts[strings.ToLower(filepath.Ext(n))] && p.wantSub(n, release)) {
			continue
		}
		if os.RemoveAll(full) == nil {
			removed++
		}
	}
	jl.Debug("aufgeräumt", "entfernt", removed, "übrig", strings.Join(listNames(dir), ", "))
}

// renameToRelease benennt das Video (und die Untertitel) nach dem Release-Ordner,
// damit FileBot über den Release-Namen abgleicht statt über ein Datei-Kürzel.
func (p *Pipeline) renameToRelease(jl logger, dir, release string) {
	videos, _ := findVideos(dir)
	if len(videos) != 1 {
		if len(videos) > 1 {
			jl.Debug("mehrere Videos – Dateinamen bleiben", "anzahl", len(videos))
		}
		return
	}
	v := videos[0]
	dst := filepath.Join(dir, release+strings.ToLower(filepath.Ext(v)))
	if v != dst {
		if err := os.Rename(v, dst); err == nil {
			jl.Debug("umbenannt für FileBot", "von", filepath.Base(v), "nach", filepath.Base(dst))
		}
	}
	// Untertitel nach Basisnamen gruppieren, damit .idx/.sub zusammenbleiben
	groups := map[string]int{}
	var order []string
	for _, n := range listNames(dir) {
		if subExts[strings.ToLower(filepath.Ext(n))] {
			base := strings.TrimSuffix(n, filepath.Ext(n))
			if _, ok := groups[base]; !ok {
				groups[base] = len(order)
				order = append(order, base)
			}
		}
	}
	for _, n := range listNames(dir) {
		ext := strings.ToLower(filepath.Ext(n))
		if !subExts[ext] {
			continue
		}
		i := groups[strings.TrimSuffix(n, filepath.Ext(n))]
		suffix := ".de.forced"
		if !p.cfg.Subs.ForcedOnly {
			suffix = ".de"
		}
		if i > 0 {
			suffix += fmt.Sprintf(".%d", i)
		}
		_ = os.Rename(filepath.Join(dir, n), filepath.Join(dir, release+suffix+ext))
	}
}

// ── Encode ───────────────────────────────────────────────────────────────────

func (p *Pipeline) encodeAll(ctx context.Context, jl logger, dir string, enc config.Encode) error {
	// Reste eines abgebrochenen Laufs entfernen
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), encodeTmpSuffix) {
			_ = os.Remove(path)
		}
		return nil
	})
	videos, err := findVideos(dir)
	if err != nil {
		return err
	}
	for _, v := range videos {
		if _, err := p.encodeFile(ctx, jl, enc, v); err != nil {
			return fmt.Errorf("%s: %w", baseName(v), err)
		}
	}
	return nil
}

// ── Filebot ──────────────────────────────────────────────────────────────────

func (p *Pipeline) filebot(ctx context.Context, jl logger, dir, out string, prof config.Profile) error {
	videos, _ := findVideos(dir)
	if len(videos) == 0 {
		// Fortsetzung nach Abbruch: Filebot lief schon, Dateien liegen im Arbeitsordner
		if hasFiles(out) {
			jl.Info("Filebot bereits gelaufen – setze mit Transfer fort")
			return nil
		}
		return errors.New("keine Videodatei zum Umbenennen")
	}
	if err := os.MkdirAll(out, 0o777); err != nil {
		return err
	}
	fb := p.cfg.Filebot
	args := []string{"-rename", dir, "-r",
		"--db", prof.DB, "--lang", fb.Lang, "--format", fb.Format,
		"--output", out, "--action", "move", "--conflict", "auto"}
	if fb.NonStrict {
		args = append(args, "-non-strict")
	}
	args = append(args, fb.ExtraArgs...)
	output, err := runCmd(ctx, p.log, "", p.cfg.Tools.Filebot, args...)
	if !hasFiles(out) {
		if err != nil {
			return err
		}
		return fmt.Errorf("Filebot hat nichts umbenannt: %s", tail(output, 800))
	}
	if err != nil {
		jl.Warn("Filebot meldet Fehler, hat aber Dateien erzeugt", "err", err)
	}
	return nil
}

func hasFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// ── Transfer ─────────────────────────────────────────────────────────────────

// transfer verschiebt die Filebot-Ausgabe ins Ziel. {plex} erzeugt eine Zwischenebene
// (Movies/ bzw. TV Shows/), deren Inhalt direkt in dest landet – wie im alten Script.
func (p *Pipeline) transfer(jl logger, out, dest string, overwrite bool) ([]string, error) {
	if err := checkDest(dest, treeSize(out)); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dest, 0o777); err != nil {
		return nil, fmt.Errorf("Ziel nicht erreichbar (Mount prüfen): %w", err)
	}
	var results []string
	var errs []error
	for _, lvl1 := range listNames(out) {
		if strings.HasPrefix(lvl1, ".") {
			continue // versteckte Dateien (FileBot-Cache o.ä.) nicht ins Ziel
		}
		src1 := filepath.Join(out, lvl1)
		fi, err := os.Stat(src1)
		if err != nil {
			continue
		}
		items := []string{src1}
		if fi.IsDir() {
			items = nil
			for _, n := range listNames(src1) {
				items = append(items, filepath.Join(src1, n))
			}
		}
		for _, it := range items {
			target := filepath.Join(dest, baseName(it))
			jl.Info("übertrage", "von", it, "nach", target)
			if err := moveTree(it, target, overwrite); err != nil {
				errs = append(errs, err)
				continue
			}
			results = append(results, target)
		}
	}
	if len(errs) > 0 {
		return results, errors.Join(errs...)
	}
	if len(results) == 0 {
		return nil, errors.New("Filebot-Ausgabe leer")
	}
	return results, nil
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
}

// ── Dry-Run ──────────────────────────────────────────────────────────────────

func (p *Pipeline) dryRun(jl logger, job state.Job, prof config.Profile) {
	var plan []string
	if sd := findSubsDir(job.Dir); sd != "" {
		plan = append(plan, "Subs entpacken aus "+sd)
	}
	heads, _ := rarHeads(job.Dir)
	for _, h := range heads {
		plan = append(plan, "entpacken: "+baseName(h))
	}
	plan = append(plan, "Encode: "+prof.Encode.Mode, "Filebot --db "+prof.DB, "Ziel: "+prof.Dest)
	jl.Info("[DRY-RUN] Plan", "schritte", strings.Join(plan, " | "))
	p.store.Update(job.ID, func(j *state.Job) {
		j.Status = state.DryRun
		j.Step = ""
		j.Result = plan
		j.FinishedAt = time.Now()
	})
}
