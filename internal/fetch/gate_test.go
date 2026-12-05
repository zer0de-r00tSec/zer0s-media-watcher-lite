package fetch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeGate struct {
	mu       sync.Mutex
	nfos     map[string]string
	finished map[string]bool
	records  int
}

func (g *fakeGate) Check(_ context.Context, name, section, nfo string, record bool) (bool, bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nfos[name] = nfo
	if record {
		g.records++
	}
	switch {
	case strings.Contains(name, "WEB"):
		return false, false, "Dupe: BluRay vorhanden"
	case strings.Contains(name, "REPACK"):
		return true, true, "REPACK ersetzt X"
	}
	return true, false, "neu"
}

func (g *fakeGate) Finished(name string, ok bool) {
	g.mu.Lock()
	g.finished[name] = ok
	g.mu.Unlock()
}

func TestGateBeforeDownload(t *testing.T) {
	e := newFetchEnv(t)
	g := &fakeGate{nfos: map[string]string{}, finished: map[string]bool{}}
	e.m.SetGate(g)
	e.run() // Baseline

	dupe := "Film.2025.German.DL.1080p.WEB.h264-GRP"
	rep := "Film.2025.German.DL.REPACK.1080p.BluRay.x264-GRP"
	for _, n := range []string{dupe, rep} {
		dir := e.release(n, true, false)
		os.WriteFile(filepath.Join(dir, n+".nfo"), []byte("IMDB: https://www.imdb.com/title/tt1234567/"), 0o644)
	}
	e.run()

	d, _ := e.m.store.Get("Filme/" + dupe)
	if d.Status != Skipped || !strings.Contains(d.Note, "Dupe") {
		t.Fatalf("Dupe: %s %q", d.Status, d.Note)
	}
	if _, err := os.Stat(filepath.Join(e.local, "Filme", dupe)); err == nil {
		t.Fatal("übersprungenes Release wurde trotzdem angelegt")
	}
	if !strings.Contains(g.nfos[dupe], "tt1234567") {
		t.Fatalf("NFO nicht gelesen: %q", g.nfos[dupe])
	}
	d, _ = e.m.store.Get("Filme/" + rep)
	if d.Status != Done || !d.Overwrite || !e.m.WantsOverwrite("Filme", rep) {
		t.Fatalf("REPACK: %+v", d)
	}
	if ok, seen := g.finished[rep]; !seen || !ok {
		t.Fatal("Finished nicht gemeldet")
	}
	// Reparatur prüft nicht erneut
	before := g.records
	if err := e.m.Repair("Filme", rep); err != nil {
		t.Fatal(err)
	}
	e.run()
	if g.records != before {
		t.Fatal("Reparatur hat den Bestand erneut gefragt")
	}
}

func TestGateDryRun(t *testing.T) {
	e := newFetchEnv(t)
	g := &fakeGate{nfos: map[string]string{}, finished: map[string]bool{}}
	e.m.SetGate(g)
	e.cfg.DryRun = true
	e.run()
	n := "Film.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(n, true, false)
	e.run()
	for i := 0; i < 100; i++ {
		if d, _ := e.m.store.Get("Filme/" + n); strings.Contains(d.Note, "überspringen") {
			if g.records != 0 {
				t.Fatal("Dry-Run hat gespeichert")
			}
			return
		}
		waitShort()
	}
	d, _ := e.m.store.Get("Filme/" + n)
	t.Fatalf("Dry-Run-Notiz: %q", d.Note)
}

func TestGateTrotzdemLaden(t *testing.T) {
	e := newFetchEnv(t)
	g := &fakeGate{nfos: map[string]string{}, finished: map[string]bool{}}
	e.m.SetGate(g)
	e.run()
	n := "Film.2025.German.DL.1080p.WEB.h264-GRP"
	e.release(n, true, false)
	e.run()
	if d, _ := e.m.store.Get("Filme/" + n); d.Status != Skipped {
		t.Fatalf("erwartet skipped, ist %s", d.Status)
	}
	if err := e.m.Retry("Filme/" + n); err != nil {
		t.Fatal(err)
	}
	e.run()
	d, _ := e.m.store.Get("Filme/" + n)
	if d.Status != Done || g.records != 1 || !g.finished[n] {
		t.Fatalf("trotzdem laden: %s, records %d, finished %v", d.Status, g.records, g.finished)
	}
}
