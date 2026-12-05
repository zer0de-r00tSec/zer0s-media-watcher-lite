package pipeline

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

var (
	videoExts = map[string]bool{".mkv": true, ".mp4": true, ".avi": true, ".m4v": true, ".ts": true, ".m2ts": true, ".wmv": true, ".mov": true}
	subExts   = map[string]bool{".srt": true, ".sub": true, ".idx": true, ".ass": true, ".ssa": true, ".sup": true, ".vtt": true}

	rarPartRe  = regexp.MustCompile(`(?i)\.part(\d+)\.rar$`)
	oldVolRe   = regexp.MustCompile(`(?i)\.(r|s|t)\d{2}$`)
	splitVolRe = regexp.MustCompile(`(?i)\.\d{3}$`)
)

// Ordner, deren Videos nie zum Release gehören
var skipVideoDirs = map[string]bool{"sample": true, "samples": true, "proof": true, "extras": true,
	"extra": true, "featurettes": true, "bonus": true, "subs": true}

const encodeTmpSuffix = ".mw-encode.mkv"
const partialSuffix = ".mwpartial"

func isVideo(name string) bool { return videoExts[strings.ToLower(filepath.Ext(name))] }

// isMarker prüft, ob ein Ordnername der FTPRush-Complete-Marker ist.
func isMarker(name, marker string) bool {
	return strings.Contains(strings.ToLower(name), strings.ToLower(marker))
}

// findVideos sucht Videodateien rekursiv (ohne Sample/Proof).
func findVideos(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			n := strings.ToLower(d.Name())
			if p != root && skipVideoDirs[n] {
				return filepath.SkipDir
			}
			return nil
		}
		if isVideo(d.Name()) && !strings.HasSuffix(d.Name(), encodeTmpSuffix) {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// rarHeads liefert die ersten Volumes aller Archive in einem Ordner (nicht rekursiv).
func rarHeads(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var heads []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if !strings.EqualFold(filepath.Ext(n), ".rar") {
			continue
		}
		if m := rarPartRe.FindStringSubmatch(n); m != nil {
			if strings.TrimLeft(m[1], "0") != "1" {
				continue // part02.rar usw.
			}
		}
		heads = append(heads, filepath.Join(dir, n))
	}
	sort.Strings(heads)
	return heads, nil
}

// dirSnapshot fasst Größe, Anzahl und jüngste Änderung eines Ordners zusammen
// (zum Erkennen, ob noch geschrieben wird).
type snapshot struct {
	Files  int
	Bytes  int64
	Newest int64
}

func dirSnapshot(root string) (snapshot, error) {
	var s snapshot
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !d.IsDir() {
			s.Files++
			s.Bytes += info.Size()
		}
		if t := info.ModTime().UnixNano(); t > s.Newest {
			s.Newest = t
		}
		return nil
	})
	return s, err
}

// ── Verschieben über Dateisystemgrenzen ──────────────────────────────────────

// ErrConflict: Ziel existiert und Überschreiben ist nicht erlaubt.
var ErrConflict = errors.New("Ziel existiert bereits")

// moveTree verschiebt Datei oder Ordner src nach dst. Ordner werden gemerged.
// Über Dateisystemgrenzen wird kopiert (mit .mwpartial-Zwischenname, fsync und
// Größenprüfung) und erst danach die Quelle gelöscht.
func moveTree(src, dst string, overwrite bool) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return moveFile(src, dst, info, overwrite)
	}
	if err := os.MkdirAll(dst, 0o777); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if err := moveTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), overwrite); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return os.Remove(src)
}

func moveFile(src, dst string, info fs.FileInfo, overwrite bool) error {
	if _, err := os.Stat(dst); err == nil {
		if !overwrite {
			return fmt.Errorf("%w: %s", ErrConflict, dst)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	return copyThenRemove(src, dst, info)
}

func copyThenRemove(src, dst string, info fs.FileInfo) error {
	tmp := dst + partialSuffix
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	buf := make([]byte, 4<<20)
	if _, err := io.CopyBuffer(out, in, buf); err != nil {
		out.Close()
		os.Remove(tmp)
		return fmt.Errorf("kopieren %s: %w", src, err)
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	st, err := os.Stat(tmp)
	if err != nil {
		return err
	}
	if st.Size() != info.Size() {
		os.Remove(tmp)
		return fmt.Errorf("Größe stimmt nach Kopie nicht: %s (%d != %d)", dst, st.Size(), info.Size())
	}
	_ = os.Chtimes(tmp, info.ModTime(), info.ModTime())
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Remove(src)
}

// removeEmptyDirs löscht leere Unterordner (bottom-up), root selbst bleibt.
func removeEmptyDirs(root string, keep func(name string) bool) {
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != root {
			if keep != nil && keep(d.Name()) {
				return filepath.SkipDir
			}
			dirs = append(dirs, p)
		}
		return nil
	})
	sort.Slice(dirs, func(a, b int) bool { return len(dirs[a]) > len(dirs[b]) })
	for _, d := range dirs {
		_ = os.Remove(d) // schlägt bei nicht-leeren Ordnern fehl
	}
}

func listNames(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}
