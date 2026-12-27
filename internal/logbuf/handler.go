package logbuf

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ZeitFormat: Zeitstempel am Zeilenanfang, z. B. "27.12.2026 21:25:00".
const ZeitFormat = "02.01.2006 15:04:05"

// Handler schreibt lesbare Logzeilen:
//
//	27.12.2026 21:25:00  WARN   Log gelöscht über die Oberfläche  release=X.2025.German
//
// Statt "time=… level=… msg=…" stehen Zeit, Level und Meldung vorn ohne Schlüssel,
// danach die Details als schlüssel=wert.
type Handler struct {
	w      io.Writer
	mu     *sync.Mutex
	level  slog.Leveler
	attrs  string // vorformatierte Attribute aus With()
	prefix string // Gruppen aus WithGroup(), mit Punkt
}

func NewHandler(w io.Writer, level slog.Leveler) *Handler {
	if level == nil {
		level = slog.LevelInfo
	}
	return &Handler{w: w, mu: &sync.Mutex{}, level: level}
}

func (h *Handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level.Level() }

func (h *Handler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	t := r.Time
	if t.IsZero() {
		t = time.Now()
	}
	b.WriteString(t.Format(ZeitFormat))
	b.WriteString("  ")
	lv := levelName(r.Level)
	b.WriteString(lv)
	b.WriteString(strings.Repeat(" ", 6-len(lv)))
	b.WriteString(strings.TrimSpace(r.Message))
	b.WriteString(h.attrs)
	first := h.attrs == ""
	r.Attrs(func(a slog.Attr) bool {
		if first {
			b.WriteString(" ")
			first = false
		}
		writeAttr(&b, h.prefix, a)
		return true
	})
	b.WriteByte('\n')
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.w, b.String())
	return err
}

func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	if len(as) == 0 {
		return h
	}
	var b strings.Builder
	if h.attrs == "" {
		b.WriteString(" ")
	}
	for _, a := range as {
		writeAttr(&b, h.prefix, a)
	}
	c := *h
	c.attrs = h.attrs + b.String()
	return &c
}

func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.prefix = h.prefix + name + "."
	return &c
}

func levelName(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "ERROR"
	case l >= slog.LevelWarn:
		return "WARN"
	case l >= slog.LevelInfo:
		return "INFO"
	}
	return "DEBUG"
}

func writeAttr(b *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			writeAttr(b, p, g)
		}
		return
	}
	b.WriteString(" ")
	b.WriteString(prefix)
	b.WriteString(a.Key)
	b.WriteString("=")
	var v string
	switch a.Value.Kind() {
	case slog.KindTime:
		v = a.Value.Time().Format(ZeitFormat)
	case slog.KindDuration:
		v = a.Value.Duration().Round(time.Millisecond).String()
	default:
		v = a.Value.String()
	}
	if needsQuote(v) {
		v = strconv.Quote(v)
	}
	b.WriteString(v)
}

func needsQuote(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if unicode.IsSpace(r) || r == '"' || r == '=' || !unicode.IsPrint(r) {
			return true
		}
	}
	return false
}

// Level liefert das Level einer Logzeile (neues und altes Format), sonst "".
func Level(z string) string {
	if _, ok := zeitstempel(z); !ok {
		return ""
	}
	if strings.HasPrefix(z, "time=") {
		for _, l := range []string{"DEBUG", "INFO", "WARN", "ERROR"} {
			if strings.Contains(z, " level="+l+" ") || strings.HasSuffix(z, " level="+l) {
				return l
			}
		}
		return ""
	}
	if len(z) <= len(ZeitFormat)+2 {
		return ""
	}
	f := strings.Fields(z[len(ZeitFormat)+2:])
	if len(f) == 0 {
		return ""
	}
	return f[0]
}
