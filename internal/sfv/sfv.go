// Package sfv prüft Releases gegen ihre SFV-Dateien (CRC32).
package sfv

import (
	"bufio"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type sfvEntry struct {
	Path string // absolut
	CRC  uint32
}

// readSFVs sammelt alle Einträge aus *.sfv im Release (inkl. Unterordner wie Subs/).
func readSFVs(root string) ([]sfvEntry, error) {
	var out []sfvEntry
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".sfv") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, ";") {
				continue
			}
			i := strings.LastIndexAny(line, " \t")
			if i < 0 {
				continue
			}
			name, crcHex := strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
			v, err := strconv.ParseUint(crcHex, 16, 32)
			if err != nil || len(crcHex) != 8 {
				continue
			}
			out = append(out, sfvEntry{Path: filepath.Join(filepath.Dir(p), name), CRC: uint32(v)})
		}
		return sc.Err()
	})
	return out, err
}

func fileCRC(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := crc32.NewIEEE()
	buf := make([]byte, 4<<20)
	if _, err := io.CopyBuffer(h, f, buf); err != nil {
		return 0, err
	}
	return h.Sum32(), nil
}

// findCaseInsensitive löst Groß/Kleinschreibung zwischen SFV und Dateiname auf.
func findCaseInsensitive(path string) string {
	if _, err := os.Stat(path); err == nil {
		return path
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return path
	}
	base := filepath.Base(path)
	for _, e := range entries {
		if strings.EqualFold(e.Name(), base) {
			return filepath.Join(filepath.Dir(path), e.Name())
		}
	}
	return path
}

// verifySFV prüft alle SFV-Einträge. Liefert fehlende und fehlerhafte Dateien.
func Verify(root string) (bad []string, checked int, err error) {
	entries, err := readSFVs(root)
	if err != nil {
		return nil, 0, err
	}
	if len(entries) == 0 {
		return nil, 0, fmt.Errorf("keine SFV im Release – CRC nicht prüfbar")
	}
	// Das Haupt-Archiv braucht eine eigene SFV – eine SFV nur in Subs/ reicht nicht.
	main := false
	for _, e := range entries {
		rel, _ := filepath.Rel(root, e.Path)
		first := strings.ToLower(strings.SplitN(filepath.ToSlash(rel), "/", 2)[0])
		if first != "subs" && first != "sub" {
			main = true
			break
		}
	}
	if !main {
		return nil, 0, fmt.Errorf("SFV des Haupt-Archivs fehlt – Release unvollständig")
	}
	for _, e := range entries {
		p := findCaseInsensitive(e.Path)
		crc, err := fileCRC(p)
		if err != nil {
			bad = append(bad, p)
			continue
		}
		checked++
		if crc != e.CRC {
			bad = append(bad, p)
		}
	}
	return bad, checked, nil
}

func FmtBad(root string, bad []string) string {
	var rel []string
	for _, b := range bad {
		r, err := filepath.Rel(root, b)
		if err != nil {
			r = b
		}
		rel = append(rel, r)
	}
	if len(rel) > 5 {
		return fmt.Sprintf("%s … (+%d)", strings.Join(rel[:5], ", "), len(rel)-5)
	}
	return strings.Join(rel, ", ")
}
