package pipeline

import (
	"context"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"media-watcher/internal/config"
	"media-watcher/internal/notify"
	"media-watcher/internal/state"
)

type env struct {
	t     *testing.T
	root  string
	cfg   *config.Config
	store *state.Store
	pipe  *Pipeline
	mgr   *Manager
}

func newEnv(t *testing.T, encodeSeries bool) *env {
	t.Helper()
	root := t.TempDir()
	td, _ := filepath.Abs("testdata")
	cfg := config.Default()
	cfg.WatchRoot = filepath.Join(root, "incoming")
	cfg.WorkDir = filepath.Join(root, "work")
	cfg.StateFile = filepath.Join(root, "config", "state.json")
	cfg.SettleSec = 0
	cfg.Tools.Extractor = filepath.Join(td, "fake-unrar")
	cfg.Tools.Filebot = filepath.Join(td, "fake-filebot")
	for name, p := range cfg.Profiles {
		p.Dest = filepath.Join(root, "dest", name)
		p.Encode.Mode = config.EncodeNever
		if name == "series" && encodeSeries {
			p.Encode = fastX265()
		}
		cfg.Profiles[name] = p
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(cfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	pipe := New(cfg, store, discard, notify.New(cfg.Telegram, discard))
	return &env{t: t, root: root, cfg: cfg, store: store, pipe: pipe, mgr: NewManager(cfg, store, pipe, discard)}
}

func (e *env) write(path, content string) {
	e.t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o777)
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		e.t.Fatal(err)
	}
}

// release legt einen Release im FTPRush-Layout an. video = Quelldatei im "Archiv".
func (e *env) release(section, name, video string, fail bool) string {
	dir := filepath.Join(e.cfg.WatchRoot, section, name)
	lower := strings.ToLower(name)
	manifest := lower + ".mkv|" + video + "\n"
	if fail {
		manifest = "FAIL\n"
	}
	e.write(filepath.Join(dir, lower+".rar"), manifest)
	e.write(filepath.Join(dir, lower+".r00"), "x")
	e.write(filepath.Join(dir, lower+".nfo"), "x")
	e.write(filepath.Join(dir, "Sample", "sample.mkv"), "x")
	de := filepath.Join(e.root, "de.srt")
	en := filepath.Join(e.root, "en.srt")
	e.write(de, "1\n00:00:00,000 --> 00:00:01,000\nHallo\n")
	e.write(en, "1\n00:00:00,000 --> 00:00:01,000\nHello\n")
	e.write(filepath.Join(dir, "Subs", "subs.rar"),
		lower+".german.forced.srt|"+de+"\n"+lower+".german.srt|"+de+"\n"+lower+".english.forced.srt|"+en+"\n")
	e.write(filepath.Join(dir, "Extras", "making.of.mkv"), "x")
	os.MkdirAll(filepath.Join(dir, "[VOLLSTÄNDIG 7F]"), 0o777)
	e.writeSFV(dir, lower+".sfv", lower+".rar", lower+".r00")
	return dir
}

// writeSFV schreibt eine echte SFV über die genannten Dateien.
func (e *env) writeSFV(dir, sfvName string, files ...string) {
	var b strings.Builder
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			e.t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %08x\n", f, crc32.ChecksumIEEE(data))
	}
	e.write(filepath.Join(dir, sfvName), b.String())
}

// runAll scannt zweimal (Stabilitätsprüfung) und verarbeitet alle eingereihten Jobs.
func (e *env) runAll() {
	e.mgr.Scan()
	e.mgr.Scan()
	for {
		select {
		case id := <-e.mgr.queue:
			e.mgr.mu.Lock()
			delete(e.mgr.queued, id)
			e.mgr.mu.Unlock()
			e.pipe.Process(context.Background(), id)
		default:
			return
		}
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestEndToEndMovie(t *testing.T) {
	e := newEnv(t, false)
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "VIDEO")
	name := "Test.Movie.2024.German.DL.1080p.BluRay.x264-GRP"
	dir := e.release("Filme", name, video, false)
	e.runAll()

	job, _ := e.store.Get("Filme/" + name)
	if job.Status != state.Done {
		t.Fatalf("Status %s, Fehler: %s", job.Status, job.Error)
	}
	target := filepath.Join(e.root, "dest", "movie", "Test Movie (2024)")
	got := listNames(target)
	want := []string{name + ".de.forced.srt", name + ".mkv"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Ziel: %v, erwartet %v (nur Video + Forced-DE)", got, want)
	}
	if exists(dir) {
		t.Fatalf("Release-Ordner sollte weg sein: %v", listNames(dir))
	}
	if hasFiles(e.cfg.WorkDir) {
		t.Fatal("Arbeitsordner nicht aufgeräumt")
	}
	// erneuter Scan darf nichts neu starten
	e.runAll()
	if j, _ := e.store.Get("Filme/" + name); j.Attempts != 1 {
		t.Fatalf("Job wurde erneut verarbeitet: %d", j.Attempts)
	}
}

func TestEndToEndSeriesDetectedInMovieSectionAndEncoded(t *testing.T) {
	needFFmpeg(t)
	e := newEnv(t, true)
	video := filepath.Join(e.root, "src.mkv")
	makeSample(t, video, "libx264")
	name := "Test.Show.S01E01.German.1080p.WEB.h264-GRP"
	e.release("Filme", name, video, false)
	e.runAll()

	job, _ := e.store.Get("Filme/" + name)
	if job.Status != state.Done || job.Kind != "series" || job.Profile != "series" {
		t.Fatalf("Status %s Kind %s Profil %s Fehler %s", job.Status, job.Kind, job.Profile, job.Error)
	}
	f := filepath.Join(e.root, "dest", "series", "Test Show", "Season 01", name+".mkv")
	if !exists(f) {
		t.Fatal("Episode fehlt im Serien-Ziel")
	}
	if v, a, _ := countStreams(t, f); v != "hevc" || a != 2 {
		t.Fatalf("erwartet hevc mit 2 Tonspuren, bekommen %s/%d", v, a)
	}
}

func TestFailedUnpackKeepsEverythingAndRetryWorks(t *testing.T) {
	e := newEnv(t, false)
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "VIDEO")
	name := "Broken.Movie.2023.German.1080p.BluRay.x264-GRP"
	dir := e.release("Filme", name, video, true)
	e.runAll()

	id := "Filme/" + name
	job, _ := e.store.Get(id)
	if job.Status != state.Failed || !strings.Contains(job.Error, "CRC") {
		t.Fatalf("erwartet failed mit CRC-Fehler, bekommen %s: %s", job.Status, job.Error)
	}
	lower := strings.ToLower(name)
	for _, f := range []string{lower + ".rar", lower + ".r00", "[VOLLSTÄNDIG 7F]"} {
		if !exists(filepath.Join(dir, f)) {
			t.Fatalf("%s wurde trotz Fehler gelöscht (alter Bug)", f)
		}
	}
	// erneuter Scan startet fehlgeschlagene Jobs nicht automatisch
	e.runAll()
	if j, _ := e.store.Get(id); j.Attempts != 1 {
		t.Fatal("fehlgeschlagener Job wurde automatisch wiederholt")
	}
	// Archiv "reparieren" und Retry
	e.write(filepath.Join(dir, lower+".rar"), lower+".mkv|"+video+"\n")
	e.writeSFV(dir, lower+".sfv", lower+".rar", lower+".r00")
	if err := e.mgr.Retry(id, false); err != nil {
		t.Fatal(err)
	}
	e.runAll()
	if j, _ := e.store.Get(id); j.Status != state.Done || j.Attempts != 2 {
		t.Fatalf("Retry: %s (%d) %s", j.Status, j.Attempts, j.Error)
	}
}

func TestConflictSkipThenOverwrite(t *testing.T) {
	e := newEnv(t, false)
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "NEW")
	name := "Test.Movie.2024.German.DL.1080p.BluRay.x264-GRP"
	existing := filepath.Join(e.root, "dest", "movie", "Test Movie (2024)", name+".mkv")
	e.write(existing, "OLD")
	e.release("Filme", name, video, false)
	e.runAll()
	id := "Filme/" + name
	if j, _ := e.store.Get(id); j.Status != state.Failed || !strings.Contains(j.Error, "existiert bereits") {
		t.Fatalf("erwartet Konflikt, bekommen %s: %s", j.Status, j.Error)
	}
	if b, _ := os.ReadFile(existing); string(b) != "OLD" {
		t.Fatal("vorhandene Datei wurde überschrieben")
	}
	if err := e.mgr.Retry(id, true); err != nil {
		t.Fatal(err)
	}
	e.runAll()
	if j, _ := e.store.Get(id); j.Status != state.Done {
		t.Fatalf("Retry+Überschreiben: %s %s", j.Status, j.Error)
	}
	if b, _ := os.ReadFile(existing); string(b) != "NEW" {
		t.Fatal("Datei wurde nicht ersetzt")
	}
}

func TestStillWritingIsNotQueued(t *testing.T) {
	e := newEnv(t, false)
	e.cfg.SettleSec = 3600
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "V")
	e.release("Filme", "X.2024.German.1080p.x264-GRP", video, false)
	e.runAll()
	if len(e.store.List()) != 0 {
		t.Fatal("Release sollte noch nicht eingereiht sein")
	}
}

func TestIgnoreKeywordsAreTokens(t *testing.T) {
	p := &Pipeline{cfg: config.Default()}
	if p.ignored("The.Sampler.2024.German.1080p-GRP") {
		t.Fatal("'Sampler' darf nicht als 'sample' ignoriert werden")
	}
	if !p.ignored("Movie.2024.German.1080p.Sample-GRP") {
		t.Fatal("Sample-Release sollte ignoriert werden")
	}
}

func TestCopyThenRemove(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.bin")
	dst := filepath.Join(dir, "sub", "a.bin")
	os.WriteFile(src, []byte(strings.Repeat("x", 5<<20)), 0o644)
	os.MkdirAll(filepath.Dir(dst), 0o777)
	info, _ := os.Stat(src)
	if err := copyThenRemove(src, dst, info); err != nil {
		t.Fatal(err)
	}
	if exists(src) || exists(dst+partialSuffix) {
		t.Fatal("Quelle oder Partial-Datei übrig")
	}
	if st, _ := os.Stat(dst); st.Size() != 5<<20 {
		t.Fatal("Größe falsch")
	}
}

// Fall aus der Praxis: Subs-Archiv im Hauptordner, idx/sub-Paare, "forced" ohne Sprache.
func TestRootSubsArchiveIdxSubUntaggedForced(t *testing.T) {
	e := newEnv(t, false)
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "VIDEO")
	name := "One.Night.Only.2026.German.DL.1080p.BluRay.x264-TM"
	dir := filepath.Join(e.cfg.WatchRoot, "Filme", name)
	sub := filepath.Join(e.root, "s.bin")
	e.write(sub, "SUB")
	var m strings.Builder
	for _, n := range []string{"", "-forced", "-eng", "-fra-forced", "-ita"} {
		fmt.Fprintf(&m, "tm-onenightonly-1080p%s.idx|%s\ntm-onenightonly-1080p%s.sub|%s\n", n, sub, n, sub)
	}
	e.write(filepath.Join(dir, "tm-onenightonly-1080p-subs.rar"), m.String())
	e.write(filepath.Join(dir, "tm-onenightonly-1080p.rar"), "tm-onenightonly-1080p.mkv|"+video+"\n")
	e.write(filepath.Join(dir, "tm-onenightonly-1080p.r00"), "x")
	e.write(filepath.Join(dir, "tm-onenightonly-1080p.nfo"), "x")
	e.writeSFV(dir, "tm-onenightonly-1080p.sfv", "tm-onenightonly-1080p.rar", "tm-onenightonly-1080p.r00")
	os.MkdirAll(filepath.Join(dir, "[VOLLSTÄNDIG 72F]"), 0o777)
	e.runAll()
	j, _ := e.store.Get("Filme/" + name)
	if j.Status != state.Done {
		t.Fatalf("%s: %s", j.Status, j.Error)
	}
	got := strings.Join(listNames(filepath.Join(e.root, "dest", "movie", "Test Movie (2024)")), "|")
	want := name + ".de.forced.idx|" + name + ".de.forced.sub|" + name + ".mkv"
	if got != want {
		t.Fatalf("Ziel:\n %s\nerwartet:\n %s", got, want)
	}
}

func TestMissingVolumeStopsBeforeUnpack(t *testing.T) {
	e := newEnv(t, false)
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "VIDEO")
	name := "Gap.Movie.2026.German.DL.1080p.BluRay.x264-GRP"
	dir := e.release("Filme", name, video, false)
	lower := strings.ToLower(name)
	os.Remove(filepath.Join(dir, lower+".r00"))
	e.runAll()
	j, _ := e.store.Get("Filme/" + name)
	if j.Status != state.Failed || !strings.Contains(j.Error, "unvollständig") {
		t.Fatalf("%s: %s", j.Status, j.Error)
	}
	if !exists(filepath.Join(dir, lower+".rar")) || exists(filepath.Join(dir, lower+".mkv")) {
		t.Fatal("bei fehlendem Volume darf nichts entpackt oder gelöscht werden")
	}
}

type fakeRepair struct{ calls []string }

func (f *fakeRepair) Repair(local, name string) error {
	f.calls = append(f.calls, local+"/"+name)
	return nil
}

func TestBadVolumeHandedBackToDownload(t *testing.T) {
	e := newEnv(t, false)
	fr := &fakeRepair{}
	e.pipe.SetRepairer(fr)
	video := filepath.Join(e.root, "src.mkv")
	e.write(video, "VIDEO")
	name := "Bad.Movie.2026.German.DL.1080p.BluRay.x264-GRP"
	dir := e.release("Filme", name, video, false)
	lower := strings.ToLower(name)
	e.write(filepath.Join(dir, lower+".r00"), "y") // gleiche Größe, falscher CRC
	e.runAll()
	if len(fr.calls) != 1 || fr.calls[0] != "Filme/"+name {
		t.Fatalf("Repair nicht aufgerufen: %v", fr.calls)
	}
	if _, ok := e.store.Get("Filme/" + name); ok {
		t.Fatal("Job sollte entfernt sein (kommt nach dem Nachladen neu)")
	}
	if exists(filepath.Join(dir, lower+".r00")) || exists(filepath.Join(dir, "[VOLLSTÄNDIG 7F]")) {
		t.Fatal("kaputte Datei und Marker müssen weg sein")
	}
	if !exists(filepath.Join(dir, lower+".rar")) {
		t.Fatal("gute Dateien müssen bleiben")
	}
}
