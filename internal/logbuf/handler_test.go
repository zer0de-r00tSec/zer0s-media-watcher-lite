package logbuf

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestHandlerLesbar(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewHandler(&buf, slog.LevelInfo))
	log.Debug("nicht zu sehen")
	log.Warn("Log gelöscht über die Oberfläche")
	log.With("job", "Film.2025.German-GRP").WithGroup("ftp").Info("Download fertig", "mb", 4200, "err", errors.New("a b"), "d", 1500*time.Millisecond)
	zeilen := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(zeilen) != 2 {
		t.Fatalf("%q", buf.String())
	}
	z := zeilen[0]
	if _, err := time.ParseInLocation(ZeitFormat, z[:len(ZeitFormat)], time.Local); err != nil {
		t.Fatalf("Zeit am Anfang: %q", z)
	}
	if !strings.HasSuffix(z, "  WARN  Log gelöscht über die Oberfläche") || strings.Contains(z, "time=") {
		t.Fatalf("Format: %q", z)
	}
	want := `  INFO  Download fertig  job=Film.2025.German-GRP ftp.mb=4200 ftp.err="a b" ftp.d=1.5s`
	if !strings.HasSuffix(zeilen[1], want) {
		t.Fatalf("\n got %q\nwant …%q", zeilen[1], want)
	}
	if Level(zeilen[0]) != "WARN" || Level(zeilen[1]) != "INFO" {
		t.Fatalf("Level: %q %q", Level(zeilen[0]), Level(zeilen[1]))
	}
	if Level("time=2026-12-01T10:00:00Z level=DEBUG msg=x") != "DEBUG" || Level("irgendwas") != "" {
		t.Fatal("altes Format / fremde Zeile")
	}
	if ts, ok := zeitstempel(zeilen[0]); !ok || time.Since(ts) > time.Minute {
		t.Fatalf("zeitstempel: %v %v", ts, ok)
	}
}
