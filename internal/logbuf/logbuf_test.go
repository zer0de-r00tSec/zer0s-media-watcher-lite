package logbuf

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func zeile(t time.Time, msg string) string {
	return fmt.Sprintf("time=%s level=INFO msg=%q\n", t.Format(time.RFC3339Nano), msg)
}

func TestAufbewahrung(t *testing.T) {
	jetzt := time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)
	pfad := filepath.Join(t.TempDir(), "media-watcher.log")
	alt := zeile(jetzt.Add(-5*24*time.Hour), "uralt") + "  Fortsetzung ohne Zeitstempel\n" +
		zeile(jetzt.Add(-4*24*time.Hour), "alt")
	frisch := zeile(jetzt.Add(-2*24*time.Hour), "vorgestern") + "  Fortsetzung bleibt\n" + zeile(jetzt.Add(-time.Hour), "eben")
	if err := os.WriteFile(pfad, []byte(alt+frisch), 0o666); err != nil {
		t.Fatal(err)
	}

	r := New(100)
	w, err := r.Persist(pfad, 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.maxAge = 3 * 24 * time.Hour
	r.mu.Unlock()
	r.Prune(jetzt)

	b, _ := os.ReadFile(pfad)
	if string(b) != frisch {
		t.Fatalf("Datei nach dem Aufräumen:\n%s\nerwartet:\n%s", b, frisch)
	}
	if got := strings.Join(r.Lines(100, ""), "\n") + "\n"; got != frisch {
		t.Fatalf("Ring nach dem Aufräumen:\n%s", got)
	}
	// Schreiben geht nach dem Umschreiben in die neue Datei weiter
	fmt.Fprint(w, zeile(jetzt, "danach"))
	b, _ = os.ReadFile(pfad)
	if !strings.HasSuffix(string(b), zeile(jetzt, "danach")) {
		t.Fatalf("nach dem Aufräumen wird nicht mehr in die Datei geschrieben:\n%s", b)
	}
	if _, err := os.Stat(pfad + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("Hilfsdatei .tmp liegengeblieben")
	}
}

func TestAufbewahrungAus(t *testing.T) {
	r := New(10)
	r.Write([]byte(zeile(time.Now().Add(-100*24*time.Hour), "sehr alt")))
	r.Prune(time.Now()) // maxAge 0 = unbegrenzt
	if len(r.Lines(10, "")) != 1 {
		t.Fatal("ohne Aufbewahrung darf nichts gelöscht werden")
	}
}
