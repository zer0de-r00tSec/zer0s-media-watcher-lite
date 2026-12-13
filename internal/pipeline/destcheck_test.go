package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDestRAM(t *testing.T) {
	ram, _, ok := fsInfo("/dev/shm")
	if !ok || !ram {
		t.Skip("/dev/shm ist hier kein tmpfs")
	}
	err := checkDest("/dev/shm/gibts-nicht-mw/Filme-4K/Movies", 1)
	if err == nil || !strings.Contains(err.Error(), "nicht eingehängt") {
		t.Fatalf("erwartet Mount-Fehler, bekam %v", err)
	}
	if _, err := os.Stat("/dev/shm/gibts-nicht-mw"); err == nil {
		t.Fatal("Prüfung darf keine Ordner anlegen")
	}
}

func TestCheckDestPlatz(t *testing.T) {
	dir := t.TempDir()
	if ram, _, ok := fsInfo(dir); !ok || ram {
		t.Skip("TempDir ungeeignet")
	}
	if err := checkDest(filepath.Join(dir, "a", "b"), 1<<20); err != nil {
		t.Fatalf("unerwartet: %v", err)
	}
	if err := checkDest(filepath.Join(dir, "a"), 1<<62); err == nil || !strings.Contains(err.Error(), "Ziel voll") {
		t.Fatalf("erwartet Ziel voll, bekam %v", err)
	}
}

func TestTreeSize(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Movies", "X"), 0o777)
	os.WriteFile(filepath.Join(dir, "Movies", "X", "a.mkv"), make([]byte, 1000), 0o666)
	os.MkdirAll(filepath.Join(dir, ".cache"), 0o777)
	os.WriteFile(filepath.Join(dir, ".cache", "z"), make([]byte, 500), 0o666)
	if n := treeSize(dir); n != 1000 {
		t.Fatalf("treeSize = %d", n)
	}
}
