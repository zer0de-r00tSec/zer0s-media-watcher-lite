package main

import (
	"path/filepath"
	"testing"

	"media-watcher/internal/config"
)

func TestConfigCmd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	if configCmd([]string{"-config", p, "init"}) != 0 {
		t.Fatal("init")
	}
	if configCmd([]string{"-config", p, "set", "process.enabled:=false", "done_root=/media/fertig",
		`ftp.sections:=[]`, "ftp.sections.0.remote=/TV-DE", "ftp.sections.0.local=Serien",
		`ftp.sections.0.filters:=["/(?i)(?=.*german)/"]`, "ftp.port:=2121", "irc.channels:=[\"#announce\"]"}) != 0 {
		t.Fatal("set")
	}
	c, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Process.Enabled || c.DoneRoot != "/media/fertig" || c.FTP.Port != 2121 || len(c.FTP.Sections) != 1 ||
		c.FTP.Sections[0].Local != "Serien" || c.FTP.Sections[0].Filters[0] != "/(?i)(?=.*german)/" || c.IRC.Channels[0] != "#announce" {
		t.Fatalf("%+v %+v", c.FTP.Sections, c)
	}
	if !c.DryRun {
		t.Fatal("init muss Dry-Run setzen")
	}
	if configCmd([]string{"-config", p, "set", "ftp.port=abc"}) == 0 {
		t.Fatal("falscher Typ muss abgelehnt werden")
	}
	if configCmd([]string{"-config", p, "get", "ftp.sections.0.remote"}) != 0 {
		t.Fatal("get")
	}
}
