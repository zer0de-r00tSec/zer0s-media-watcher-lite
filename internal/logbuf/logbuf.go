// Package logbuf hält die letzten Log-Zeilen für die Web-Oberfläche vor.
package logbuf

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

type Ring struct {
	mu    sync.Mutex
	lines []string
	max   int
	part  []byte

	// Aufbewahrung (SetMaxAge): Zeilen älter als maxAge fliegen aus Ring und Datei
	maxAge time.Duration
	fmu    sync.Mutex // schützt file beim Umschreiben
	path   string
	file   *os.File
	pruner sync.Once
}

func New(max int) *Ring { return &Ring{max: max} }

// Write implementiert io.Writer (zeilenweise).
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data := append(r.part, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		r.lines = append(r.lines, string(data[:i]))
		data = data[i+1:]
	}
	r.part = append([]byte(nil), data...)
	if over := len(r.lines) - r.max; over > 0 {
		r.lines = append([]string(nil), r.lines[over:]...)
	}
	return len(p), nil
}

// Lines liefert die letzten n Zeilen, optional gefiltert (Teilstring).
func (r *Ring) Lines(n int, filter string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for i := len(r.lines) - 1; i >= 0 && len(out) < n; i-- {
		if filter == "" || strings.Contains(r.lines[i], filter) {
			out = append(out, r.lines[i])
		}
	}
	for a, b := 0, len(out)-1; a < b; a, b = a+1, b-1 {
		out[a], out[b] = out[b], out[a]
	}
	return out
}

// Persist hängt alle Zeilen zusätzlich an eine Datei an und lädt beim Start deren Ende.
// Wird die Datei größer als maxBytes, bleibt beim Start nur die zweite Hälfte erhalten.
// Mit SetMaxAge werden außerdem Zeilen gelöscht, die älter sind (beim Start und stündlich).
func (r *Ring) Persist(path string, maxBytes int64) (io.Writer, error) {
	if b, err := os.ReadFile(path); err == nil {
		if int64(len(b)) > maxBytes {
			b = b[int64(len(b))-maxBytes/2:]
			if i := bytes.IndexByte(b, '\n'); i >= 0 {
				b = b[i+1:]
			}
			_ = os.WriteFile(path, b, 0o666)
		}
		r.Write(b)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		return nil, err
	}
	r.fmu.Lock()
	r.path, r.file = path, f
	r.fmu.Unlock()
	return fileWriter{r}, nil
}

type fileWriter struct{ r *Ring }

func (w fileWriter) Write(p []byte) (int, error) {
	w.r.fmu.Lock()
	defer w.r.fmu.Unlock()
	if w.r.file == nil {
		return len(p), nil
	}
	return w.r.file.Write(p)
}

// Clear leert Ring und Log-Datei.
func (r *Ring) Clear() error {
	r.mu.Lock()
	r.lines, r.part = nil, nil
	r.mu.Unlock()
	r.fmu.Lock()
	defer r.fmu.Unlock()
	if r.file == nil {
		return nil
	}
	return r.file.Truncate(0)
}

// SetMaxAge setzt die Aufbewahrung (0 = unbegrenzt), räumt sofort auf und danach stündlich.
func (r *Ring) SetMaxAge(d time.Duration) {
	r.mu.Lock()
	r.maxAge = d
	r.mu.Unlock()
	r.Prune(time.Now())
	r.pruner.Do(func() {
		go func() {
			for range time.Tick(time.Hour) {
				r.Prune(time.Now())
			}
		}()
	})
}

// Prune entfernt Zeilen, deren Zeitstempel älter als maxAge vor jetzt ist – im Ring und in der Datei.
// Zeilen ohne erkennbaren Zeitstempel folgen der Zeile davor.
func (r *Ring) Prune(jetzt time.Time) {
	r.mu.Lock()
	alter := r.maxAge
	if alter <= 0 {
		r.mu.Unlock()
		return
	}
	grenze := jetzt.Add(-alter)
	r.lines = behalten(r.lines, grenze)
	r.mu.Unlock()

	r.fmu.Lock()
	defer r.fmu.Unlock()
	if r.path == "" {
		return
	}
	alt, err := os.ReadFile(r.path)
	if err != nil {
		return
	}
	var zeilen []string
	sc := bufio.NewScanner(bytes.NewReader(alt))
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		zeilen = append(zeilen, sc.Text())
	}
	neu := behalten(zeilen, grenze)
	if len(neu) == len(zeilen) {
		return
	}
	tmp := r.path + ".tmp"
	inhalt := strings.Join(neu, "\n")
	if len(neu) > 0 {
		inhalt += "\n"
	}
	if err := os.WriteFile(tmp, []byte(inhalt), 0o666); err != nil {
		return
	}
	if err := os.Rename(tmp, r.path); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if r.file != nil {
		_ = r.file.Close()
	}
	r.file, _ = os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
}

// behalten: ab der ersten Zeile, deren Zeitstempel >= grenze ist (Log ist zeitlich sortiert).
func behalten(zeilen []string, grenze time.Time) []string {
	for i, z := range zeilen {
		if t, ok := zeitstempel(z); ok && !t.Before(grenze) {
			return append([]string(nil), zeilen[i:]...)
		}
	}
	// keine Zeile mit Zeitstempel im Zeitraum: alles mit Zeitstempel ist alt
	for _, z := range zeilen {
		if _, ok := zeitstempel(z); ok {
			return nil
		}
	}
	return zeilen
}

// zeitstempel liest die Zeit am Zeilenanfang: "27.12.2026 21:25:00 …" (Handler) oder
// "time=…" (altes Format des slog-TextHandlers, steht ggf. noch in media-watcher.log).
func zeitstempel(z string) (time.Time, bool) {
	if len(z) >= len(ZeitFormat) && z[0] >= '0' && z[0] <= '9' {
		t, err := time.ParseInLocation(ZeitFormat, z[:len(ZeitFormat)], time.Local)
		return t, err == nil
	}
	if !strings.HasPrefix(z, "time=") {
		return time.Time{}, false
	}
	v := z[5:]
	if i := strings.IndexByte(v, ' '); i >= 0 {
		v = v[:i]
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	return t, err == nil
}
