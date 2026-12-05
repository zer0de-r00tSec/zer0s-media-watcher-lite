package fetch

import (
	"bytes"
	"context"
	"fmt"
	"hash/crc32"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/ftp/ftptest"
	"media-watcher/internal/notify"
)

type fenv struct {
	t     *testing.T
	srv   *ftptest.Server
	cfg   *config.Config
	m     *Manager
	local string
}

func newFetchEnv(t *testing.T) *fenv {
	t.Helper()
	site := t.TempDir()
	srv := &ftptest.Server{Root: site, User: "user", Password: "geheim", TLS: true}
	addr, err := srv.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)

	root := t.TempDir()
	cfg := config.Default()
	cfg.WatchRoot = filepath.Join(root, "incoming")
	cfg.FTP.Enabled = true
	cfg.FTP.Host, cfg.FTP.Port, cfg.FTP.User, cfg.FTP.Password = host, p, "user", "geheim"
	cfg.FTP.TimeoutSec = 5
	cfg.FTP.MinFreeGB = 0
	cfg.FTP.Connections = 2
	cfg.FTP.MaxAttempts = 3
	cfg.FTP.RetryDelaySec = 0
	cfg.FTP.StateFile = filepath.Join(root, "downloads.json")
	cfg.FTP.SkipNuked = true
	cfg.FTP.Sections = []config.FTPSection{{Remote: "/MOVIES-DE", Local: "Filme",
		Filters: []string{`var %AllowFilterMovies = /(?i)(?=.*german)(?=.*202[0-9])(?=.*[._-](bluray|web)[._-])/`}}}
	os.MkdirAll(filepath.Join(site, "MOVIES-DE"), 0o777)
	st, err := OpenStore(cfg.FTP.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	discard := slogDiscard()
	m, err := NewManager(cfg, st, discard, notify.New(cfg.Telegram, discard))
	if err != nil {
		t.Fatal(err)
	}
	return &fenv{t: t, srv: srv, cfg: cfg, m: m, local: cfg.WatchRoot}
}

// release legt einen Release auf der Site an (3 RARs + SFV, Subs, Sample).
func (e *fenv) release(name string, complete bool, badCRC bool) string {
	dir := filepath.Join(e.srv.Root, "MOVIES-DE", name)
	os.MkdirAll(filepath.Join(dir, "Sample"), 0o777)
	os.MkdirAll(filepath.Join(dir, "Subs"), 0o777)
	sfv := "; generated\r\n"
	for i, ext := range []string{"rar", "r00", "r01"} {
		data := bytes.Repeat([]byte(fmt.Sprintf("%s-%d|", name, i)), 50000+i*1000)
		fn := fmt.Sprintf("%s.%s", name, ext)
		os.WriteFile(filepath.Join(dir, fn), data, 0o644)
		crc := crc32.ChecksumIEEE(data)
		if badCRC && i == 1 {
			crc++
		}
		sfv += fmt.Sprintf("%s %08x\r\n", fn, crc)
	}
	os.WriteFile(filepath.Join(dir, name+".sfv"), []byte(sfv), 0o644)
	os.WriteFile(filepath.Join(dir, name+".nfo"), []byte("nfo"), 0o644)
	subs := []byte("subsdata")
	os.WriteFile(filepath.Join(dir, "Subs", "subs.rar"), subs, 0o644)
	os.WriteFile(filepath.Join(dir, "Subs", "subs.sfv"), []byte(fmt.Sprintf("subs.rar %08X\n", crc32.ChecksumIEEE(subs))), 0o644)
	os.WriteFile(filepath.Join(dir, "Sample", "sample.mkv"), []byte("sample"), 0o644)
	if complete {
		e.complete(name)
	}
	return dir
}

func (e *fenv) complete(name string) {
	os.MkdirAll(filepath.Join(e.srv.Root, "MOVIES-DE", name, "[BOT] - ( 1M 6F - COMPLETE ) - [BOT]"), 0o777)
}

// run: ein Poll + alle eingereihten Downloads synchron
func (e *fenv) run() {
	ctx := context.Background()
	e.m.Poll(ctx)
	for {
		select {
		case id := <-e.m.queue:
			e.m.mu.Lock()
			delete(e.m.queued, id)
			e.m.mu.Unlock()
			e.m.download(ctx, id)
		default:
			return
		}
	}
}

func TestFetchFlow(t *testing.T) {
	e := newFetchEnv(t)
	old := "Old.Movie.2024.German.DL.1080p.BluRay.x264-GRP"
	e.release(old, true, false)
	e.run() // erster Poll -> Baseline
	if _, ok := e.m.store.Get("Filme/" + old); ok {
		t.Fatal("vorhandener Release darf beim ersten Start nicht geladen werden")
	}

	name := "New.Movie.2025.German.DL.1080p.BluRay.x264-GRP"
	e.release(name, false, false)
	e.release("Other.Movie.2025.1080p.BluRay.x264-GRP", true, false) // nicht German
	e.release("[NUKED]-Bad.Movie.2025.German.1080p.BluRay.x264-GRP", true, false)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Waiting {
		t.Fatalf("ohne COMPLETE erwartet waiting, ist %s", d.Status)
	}
	if len(e.m.store.List()) != 1 {
		t.Fatalf("nur ein Treffer erwartet: %+v", e.m.store.List())
	}

	// Abbruch mitten in einer Datei -> Fortsetzung
	e.srv.FailRetr = name + ".r00"
	e.srv.FailAfter = 30000
	e.complete(name)
	e.run()
	d, _ = e.m.store.Get("Filme/" + name)
	if d.Status != Done {
		t.Fatalf("Status %s: %s", d.Status, d.Error)
	}
	local := filepath.Join(e.local, "Filme", name)
	if _, err := os.Stat(filepath.Join(local, name+".nfo")); err == nil {
		t.Fatal("NFO hätte nicht geladen werden sollen")
	}
	for _, f := range []string{name + ".rar", name + ".r00", name + ".r01", name + ".sfv", "Subs/subs.rar"} {
		if _, err := os.Stat(filepath.Join(local, f)); err != nil {
			t.Fatalf("%s fehlt", f)
		}
	}
	if _, err := os.Stat(filepath.Join(local, "Sample")); err == nil {
		t.Fatal("Sample hätte nicht geladen werden sollen")
	}
	if _, err := os.Stat(filepath.Join(local, "[VOLLSTÄNDIG 6F]")); err != nil {
		t.Fatalf("Marker fehlt: %v", listDir(local))
	}
	if _, err := os.Stat(filepath.Join(local, "[BOT] - ( 1M 6F - COMPLETE ) - [BOT]")); err == nil {
		t.Fatal("Site-Marker hätte nicht übernommen werden sollen")
	}
	if d.Bytes != d.Total || d.Total == 0 {
		t.Fatalf("Fortschritt %d/%d", d.Bytes, d.Total)
	}
	// erneuter Poll lädt nichts doppelt
	retrs := e.srv.Retrs.Load()
	e.run()
	if e.srv.Retrs.Load() != retrs {
		t.Fatal("Release wurde erneut geladen")
	}
}

func TestFetchCRCErrorRetriesThenDeletes(t *testing.T) {
	e := newFetchEnv(t)
	e.run() // Baseline (leer)
	name := "Crc.Movie.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(name, true, true) // eine Datei passt dauerhaft nicht zur SFV
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Failed || !strings.Contains(d.Error, "Incomplete nach 3 Versuchen") {
		t.Fatalf("erwartet Incomplete, bekommen %s: %s", d.Status, d.Error)
	}
	if _, err := os.Stat(filepath.Join(e.local, "Filme", name)); !os.IsNotExist(err) {
		t.Fatal("Ordner hätte gelöscht werden sollen")
	}
}

func TestFetchCRCErrorHealsOnRetry(t *testing.T) {
	e := newFetchEnv(t)
	e.run()
	name := "Heal.Movie.2025.German.DL.1080p.WEB.h264-GRP"
	dir := e.release(name, true, false)
	// lokal eine kaputte Datei vorlegen (gleiche Größe, falscher Inhalt)
	local := filepath.Join(e.local, "Filme", name)
	os.MkdirAll(local, 0o777)
	good, _ := os.ReadFile(filepath.Join(dir, name+".r00"))
	broken := bytes.Repeat([]byte("Z"), len(good))
	os.WriteFile(filepath.Join(local, name+".r00"), broken, 0o644)
	e.m.Announce("complete", "MOVIES-DE", name)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Done {
		t.Fatalf("%s: %s", d.Status, d.Error)
	}
	if b, _ := os.ReadFile(filepath.Join(local, name+".r00")); !bytes.Equal(b, good) {
		t.Fatal("kaputte Datei wurde nicht neu geladen")
	}
}

func TestRepairRequeues(t *testing.T) {
	e := newFetchEnv(t)
	e.run()
	name := "Rep.Movie.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(name, true, false)
	e.run()
	local := filepath.Join(e.local, "Filme", name)
	os.Remove(filepath.Join(local, name+".r01"))
	if err := e.m.Repair("Filme", name); err != nil {
		t.Fatal(err)
	}
	e.run()
	if _, err := os.Stat(filepath.Join(local, name+".r01")); err != nil {
		t.Fatal("fehlende Datei nicht nachgeladen")
	}
	if d, _ := e.m.store.Get("Filme/" + name); d.Status != Done || d.Repairs != 1 {
		t.Fatalf("%s %d", d.Status, d.Repairs)
	}
}

func TestFetchWrongPassword(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.FTP.Password = "falsch"
	e.m.Poll(context.Background())
	if _, msg := e.m.Status(); msg == "" {
		t.Fatal("Login-Fehler sollte angezeigt werden")
	}
	_ = time.Now
}

func listDir(p string) []string {
	es, _ := os.ReadDir(p)
	var n []string
	for _, e := range es {
		n = append(n, e.Name())
	}
	return n
}

func TestFetchDryRunAndDisabledSection(t *testing.T) {
	e := newFetchEnv(t)
	off := false
	e.cfg.FTP.Sections = append(e.cfg.FTP.Sections, config.FTPSection{Enabled: &off, Remote: "/TV", Local: "Serien"})
	os.MkdirAll(filepath.Join(e.srv.Root, "TV"), 0o777)
	e.cfg.DryRun = true
	m, err := NewManager(e.cfg, e.m.store, slogDiscard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.sections) != 1 {
		t.Fatalf("ausgeschaltete Section darf nicht gepollt werden: %d", len(m.sections))
	}
	e.m = m
	e.run() // Baseline
	name := "Dry.Movie.2025.German.DL.1080p.BluRay.x264-GRP"
	e.release(name, true, false)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != DryRun || e.srv.Retrs.Load() != 0 {
		t.Fatalf("Dry-Run: Status %s, RETR %d", d.Status, e.srv.Retrs.Load())
	}
	if _, err := os.Stat(filepath.Join(e.local, "Filme", name)); err == nil {
		t.Fatal("im Dry-Run darf nichts lokal angelegt werden")
	}
}

func TestFetchSkipsDotfilesAndUnretrievable(t *testing.T) {
	e := newFetchEnv(t)
	e.run() // Baseline
	name := "Dot.Movie.2025.German.DL.1080p.BluRay.x264-GRP"
	dir := e.release(name, false, false)
	os.WriteFile(filepath.Join(dir, ".message"), []byte("msg"), 0o644)
	os.WriteFile(filepath.Join(dir, ".imdb"), []byte("imdb"), 0o644)
	os.WriteFile(filepath.Join(dir, name+".nzb"), []byte("nzb"), 0o644)
	os.WriteFile(filepath.Join(dir, "blocked.jpg"), []byte("jpg"), 0o644)
	e.srv.NoRetrieve = []string{".message", "blocked.jpg"}
	e.complete(name)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Done {
		t.Fatalf("Status %s: %s", d.Status, d.Error)
	}
	local := filepath.Join(e.local, "Filme", name)
	for _, f := range []string{".message", ".imdb", name + ".nzb", "blocked.jpg"} {
		if _, err := os.Stat(filepath.Join(local, f)); err == nil {
			t.Errorf("%s hätte übersprungen werden sollen", f)
		}
	}
	if _, err := os.Stat(filepath.Join(local, name+".rar")); err != nil {
		t.Fatal("RAR fehlt")
	}
}

func TestIRCAnnounceAndArchiveFallback(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.IRC.Enabled = true // Site-Abfrage aus
	if e.m.Polling() {
		t.Fatal("mit IRC darf nicht gepollt werden")
	}
	drain := func() {
		for {
			select {
			case id := <-e.m.queue:
				e.m.mu.Lock()
				delete(e.m.queued, id)
				e.m.mu.Unlock()
				e.m.download(context.Background(), id)
			default:
				return
			}
		}
	}
	name := "Irc.Movie.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(name, false, false)
	e.m.Announce("new", "MOVIES-DE", name)
	e.m.Announce("new", "MOVIES-DE", "Nope.Movie.2025.1080p.WEB.h264-GRP") // Filter passt nicht
	e.m.Announce("complete", "UNBEKANNT", name)                            // Section nicht konfiguriert
	if d, _ := e.m.store.Get("Filme/" + name); d.Status != Waiting {
		t.Fatalf("nach NEU erwartet waiting, ist %s", d.Status)
	}
	if len(e.m.store.List()) != 1 {
		t.Fatalf("nur ein Eintrag erwartet")
	}
	e.m.Announce("complete", "movies-de", name)
	drain()
	if d, _ := e.m.store.Get("Filme/" + name); d.Status != Done {
		t.Fatalf("nach KOMPLETT: %s %s", d.Status, d.Error)
	}

	// Archiv: Release wurde auf der Site nach /_ARCHIVE/MOVIES-DE verschoben
	name2 := "Arch.Movie.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(name2, true, false)
	e.m.Announce("complete", "MOVIES-DE", name2)
	os.MkdirAll(filepath.Join(e.srv.Root, "_ARCHIVE"), 0o777)
	if err := os.Rename(filepath.Join(e.srv.Root, "MOVIES-DE", name2), filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE")); err != nil {
		os.MkdirAll(filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE"), 0o777)
	}
	os.MkdirAll(filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE"), 0o777)
	os.Rename(filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE"), filepath.Join(e.srv.Root, "_ARCHIVE", "tmp"))
	os.MkdirAll(filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE"), 0o777)
	os.Rename(filepath.Join(e.srv.Root, "_ARCHIVE", "tmp"), filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE", name2))
	drain()
	d, _ := e.m.store.Get("Filme/" + name2)
	if d.Status != Done || d.Remote != "/_ARCHIVE/MOVIES-DE/"+name2 {
		t.Fatalf("Archiv-Fallback: %s %s %s", d.Status, d.Remote, d.Error)
	}
}

// Release wurde ins Archiv verschoben, in der Section blieb ein leerer Ordner zurück.
func TestArchiveFallbackLeererOrdner(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.FTP.RetryDelaySec = 0
	e.run() // Baseline
	name := "Pressure.2026.GERMAN.DL.1080p.WEB.H264-MGE"
	e.release(name, true, false)
	src := filepath.Join(e.srv.Root, "MOVIES-DE", name)
	dst := filepath.Join(e.srv.Root, "_ARCHIVE", "MOVIES-DE", name)
	os.MkdirAll(filepath.Dir(dst), 0o777)
	if err := os.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	// leerer Rest in der Section, nur mit dem Zipscript-Tag
	os.MkdirAll(filepath.Join(src, "[XX] - ( 1M 2F - COMPLETE ) - [XX]"), 0o777)
	os.MkdirAll(filepath.Join(src, "[XX]-sample"), 0o777)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Done || d.Remote != "/_ARCHIVE/MOVIES-DE/"+name || d.Attempts != 1 {
		t.Fatalf("erwartet Download aus dem Archiv im 1. Versuch: %s %s %q", d.Status, d.Remote, d.Note)
	}
}

// Weder in der Section noch im Archiv: nach 3 Versuchen aufgeben statt 50.
func TestReleaseWegNachDreiVersuchen(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.FTP.RetryDelaySec = 0
	e.run()
	name := "Weg.2026.GERMAN.DL.1080p.WEB.H264-MGE"
	e.release(name, true, false)
	dir := filepath.Join(e.srv.Root, "MOVIES-DE", name)
	os.RemoveAll(dir)
	os.MkdirAll(filepath.Join(dir, "[XX] - ( 1M 2F - COMPLETE ) - [XX]"), 0o777) // nur der Tag, im Archiv nichts
	e.cfg.FTP.MaxAttempts = 50
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Failed || !strings.Contains(d.Error, "auch nicht im Archiv") || !strings.Contains(d.Note, "Versuch 3/50") {
		t.Fatalf("%s %q %q", d.Status, d.Error, d.Note)
	}
}

// "553 Permission denied." ist kein unretrievable: nicht überspringen, sondern als Fehler
// mit der Site-Antwort melden – und nicht 50x wiederholen.
func TestRetr553OhneUnretrievableIstFehler(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.FTP.RetryDelaySec = 0
	e.cfg.FTP.MaxAttempts = 50
	e.run()
	name := "Pressure.2026.GERMAN.DL.1080p.WEB.H264-MGE"
	e.release(name, true, false)
	e.srv.DenyRetr = []string{name + ".rar"}
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Failed || !strings.Contains(d.Error, "Permission denied") || !strings.Contains(d.Note, "Versuch 3/50") {
		t.Fatalf("%s %q %q", d.Status, d.Error, d.Note)
	}
}

// Site erlaubt nur 1 gleichzeitigen Download, eingestellt sind 4 Verbindungen:
// nicht abbrechen, sondern auf 1 Verbindung runtergehen und fertig laden.
func TestSiteLimitWenigerVerbindungen(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.FTP.Connections = 4
	e.srv.MaxSimRetr = 1
	e.srv.RetrDelay = 100 * time.Millisecond
	e.run()
	name := "Pressure.2026.GERMAN.DL.1080p.WEB.H264-MGE"
	e.release(name, true, false)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Done || d.Attempts != 1 {
		t.Fatalf("%s %q %q (Versuche %d)", d.Status, d.Error, d.Note, d.Attempts)
	}
	if e.srv.BusyHits.Load() == 0 {
		t.Fatal("Limit wurde im Test nie erreicht")
	}
	if got := e.m.simLimit.Load(); got != 1 {
		t.Fatalf("gelerntes Limit %d, erwartet 1", got)
	}
}

// Fremde Sitzung belegt den einzigen Slot: warten, dann laden – kein Fehlschlag.
func TestSiteLimitWarten(t *testing.T) {
	old := busyWait
	busyWait = 100 * time.Millisecond
	defer func() { busyWait = old }()
	e := newFetchEnv(t)
	e.cfg.FTP.Connections = 1
	e.srv.MaxSimRetr = 1
	e.run()
	name := "Warte.2026.GERMAN.DL.1080p.WEB.H264-MGE"
	e.release(name, true, false)
	e.srv.HoldRetrSlot(time.Second)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Done || d.Attempts != 1 || e.srv.BusyHits.Load() == 0 {
		t.Fatalf("%s %q %q busy=%d", d.Status, d.Error, d.Note, e.srv.BusyHits.Load())
	}
}

func TestOhneVerarbeitungNachDoneRoot(t *testing.T) {
	e := newFetchEnv(t)
	e.cfg.Process.Enabled = false
	e.cfg.DoneRoot = filepath.Join(t.TempDir(), "fertig")
	e.run()
	name := "Done.Movie.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(name, true, false)
	e.run()
	d, _ := e.m.store.Get("Filme/" + name)
	if d.Status != Done {
		t.Fatalf("%s: %s", d.Status, d.Error)
	}
	dst := filepath.Join(e.cfg.DoneRoot, "Filme", name)
	if _, err := os.Stat(filepath.Join(dst, name+".rar")); err != nil {
		t.Fatalf("nicht verschoben: %v", listDir(dst))
	}
	if _, err := os.Stat(filepath.Join(e.local, "Filme", name)); !os.IsNotExist(err) {
		t.Fatal("Download-Ordner sollte weg sein")
	}
	for _, f := range listDir(dst) {
		if strings.HasPrefix(f, "[VOLLST") {
			t.Fatal("ohne Verarbeitung kein Marker")
		}
	}
	// gleicher Release erneut auf der Site: lokal (im Fertig-Ordner) vorhanden -> nicht doppelt
	if !e.m.existsLocal("Filme", name) {
		t.Fatal("existsLocal sollte done_root kennen")
	}
}

func TestMoveDirPerKopie(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a")
	os.MkdirAll(filepath.Join(src, "Subs"), 0o777)
	os.WriteFile(filepath.Join(src, "Subs", "x.rar"), []byte("123"), 0o644)
	dst := filepath.Join(t.TempDir(), "b")
	os.MkdirAll(dst+".mwpartial", 0o777) // Rest eines abgebrochenen Versuchs
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "Subs", "x.rar")); string(b) != "123" {
		t.Fatal("Inhalt fehlt")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("Quelle sollte gelöscht sein")
	}
}
