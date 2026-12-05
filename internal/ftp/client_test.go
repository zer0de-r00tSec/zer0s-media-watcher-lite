package ftp

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"media-watcher/internal/ftp/ftptest"
)

func startServer(t *testing.T, tlsOn bool) (*ftptest.Server, Config) {
	t.Helper()
	root := t.TempDir()
	srv := &ftptest.Server{Root: root, User: "u", Password: "p", TLS: tlsOn}
	addr, err := srv.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	mode := "none"
	if tlsOn {
		mode = "explicit"
	}
	return srv, Config{Host: host, Port: p, User: "u", Password: "p", TLS: mode,
		InsecureSkipVerify: true, ProtectData: tlsOn, Timeout: 5 * time.Second}
}

func TestListAndRetrTLS(t *testing.T) {
	for _, tlsOn := range []bool{true, false} {
		srv, cfg := startServer(t, tlsOn)
		rel := filepath.Join(srv.Root, "MOVIES", "Test.Movie.2024.German.1080p.BluRay.x264-GRP")
		os.MkdirAll(filepath.Join(rel, "[BOT] - ( 1M 2F - COMPLETE ) - [BOT]"), 0o777)
		data := bytes.Repeat([]byte("abcdef"), 100000)
		os.WriteFile(filepath.Join(rel, "a.rar"), data, 0o644)

		ctx := context.Background()
		c, err := Dial(ctx, cfg)
		if err != nil {
			t.Fatalf("tls=%v: %v", tlsOn, err)
		}
		ents, err := c.List(ctx, "/MOVIES/Test.Movie.2024.German.1080p.BluRay.x264-GRP")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range ents {
			names = append(names, e.Name)
		}
		got := strings.Join(names, "|")
		if !strings.Contains(got, "[BOT] - ( 1M 2F - COMPLETE ) - [BOT]") || !strings.Contains(got, "a.rar") {
			t.Fatalf("LIST: %s", got)
		}
		var buf bytes.Buffer
		buf.Write(data[:1000])
		n, err := c.Retr(ctx, "/MOVIES/Test.Movie.2024.German.1080p.BluRay.x264-GRP/a.rar", 1000, &buf)
		if err != nil || n != int64(len(data)-1000) || !bytes.Equal(buf.Bytes(), data) {
			t.Fatalf("RETR mit REST: n=%d err=%v", n, err)
		}
		// zweiter Transfer auf derselben Verbindung
		if _, err := c.List(ctx, "/MOVIES"); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
}

func TestWrongPassword(t *testing.T) {
	_, cfg := startServer(t, true)
	cfg.Password = "x"
	if _, err := Dial(context.Background(), cfg); err == nil || !IsPermanent(err) {
		t.Fatalf("erwartet 530, bekommen %v", err)
	}
}

func TestParseListGlftpd(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	in := "total 12\r\n" +
		"drwxrwxrwx   3 user     NoGroup         0 Nov 22 11:05 Some.Movie.2024.German.DL.1080p.BluRay.x264-GRP\r\n" +
		"drwxrwxrwx   2 glftpd   glftpd          0 Nov 22 11:30 [BOT] - ( 34575M 73F - COMPLETE ) - [BOT]\r\n" +
		"-rw-r--r--   1 user     NoGroup  500000000 Dec 30  2025 some.r00\r\n" +
		"lrwxrwxrwx   1 glftpd   glftpd         20 Nov 22 11:30 (incomplete)-x -> ../x\r\n"
	es := ParseList(in, now)
	if len(es) != 4 {
		t.Fatalf("4 Einträge erwartet: %+v", es)
	}
	if !es[0].IsDir || es[1].Name != "[BOT] - ( 34575M 73F - COMPLETE ) - [BOT]" || es[2].Size != 500000000 {
		t.Fatalf("%+v", es)
	}
	if es[2].Time.Year() != 2025 || es[0].Time.Year() != 2026 {
		t.Fatalf("Datum falsch: %v %v", es[2].Time, es[0].Time)
	}
	if es[3].Name != "(incomplete)-x" {
		t.Fatalf("Symlink-Name: %q", es[3].Name)
	}
}

// glftpd: "LIST <fehlt>" gibt eine leere Liste, CWD aber 550 – List muss den Fehler liefern.
func TestListFehlenderOrdner(t *testing.T) {
	srv, cfg := startServer(t, true)
	os.MkdirAll(filepath.Join(srv.Root, "MOVIE-DE-1080p", "Da"), 0o777)
	ctx := context.Background()
	c, err := Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.List(ctx, "/MOVIE-DE-1080p/Pressure.2026.GERMAN.DL.1080p.WEB.H264-MGE")
	if !IsPermanent(err) {
		t.Fatalf("erwartet 550, bekam %v", err)
	}
	// Verbindung bleibt nutzbar
	if ents, err := c.List(ctx, "/MOVIE-DE-1080p"); err != nil || len(ents) != 1 {
		t.Fatalf("danach: %v %v", ents, err)
	}
}
