package pipeline

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// existingAncestor liefert den Pfad selbst oder den nächsten vorhandenen Elternordner.
func existingAncestor(p string) string {
	p = filepath.Clean(p)
	for {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p
		}
		p = parent
	}
}

// treeSize summiert die Dateigrößen unter root (versteckte Einträge wie beim Transfer ausgenommen).
func treeSize(root string) uint64 {
	var n uint64
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != root && len(d.Name()) > 0 && d.Name()[0] == '.' {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += uint64(fi.Size())
			}
		}
		return nil
	})
	return n
}

// checkDest prüft VOR dem Anlegen von Ordnern, ob das Ziel wirklich eingehängt ist
// und genug Platz hat. need = Größe dessen, was übertragen werden soll.
func checkDest(dest string, need uint64) error {
	anc := existingAncestor(dest)
	ram, free, ok := fsInfo(anc)
	if !ok {
		return nil // unbekannt – nicht blockieren
	}
	if ram {
		return fmt.Errorf("Ziel nicht eingehängt: %s liegt im RAM-Dateisystem (%s) – Share in Unassigned Devices einhängen oder Ziel im Profil korrigieren", dest, anc)
	}
	if need > 0 && free < need {
		return fmt.Errorf("Ziel voll: %s – %d MB nötig, %d MB frei", anc, need>>20, free>>20)
	}
	return nil
}
