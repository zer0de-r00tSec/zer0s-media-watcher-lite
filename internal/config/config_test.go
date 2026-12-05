package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if c.FTP.Enabled || len(c.Warnings) == 0 {
		t.Error("ohne Zugangsdaten muss FTP mit Hinweis ausgeschaltet werden")
	}
	if !c.DryRun {
		t.Error("Beispiel sollte dry_run aktiv haben")
	}
	m := c.Profiles["movie"].Encode
	if m.Mode != EncodeX265 || m.CRF != 18 || len(m.SkipCodecs) == 0 || !m.SkipHDR || !m.KeepIfLarger {
		t.Errorf("Profil-Defaults nicht gemerged: %+v", m)
	}
	if c.Profiles["movie4k"].Encode.Mode != EncodeNever {
		t.Error("4K sollte nie encodiert werden")
	}
}

func TestEnvOverridesAndValidation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(`{"telegram":{"enabled":true,"chat_id":"1"},"profiles":{"movie":{"dest":"/x"}}}`), 0o644)
	if _, err := Load(p); err == nil {
		t.Fatal("fehlende Ziele/Token sollten Fehler liefern")
	}
	t.Setenv("MW_TELEGRAM_TOKEN", "abc")
	os.WriteFile(p, []byte(`{"telegram":{"enabled":true,"chat_id":"1"},"profiles":{
		"movie":{"dest":"/a"},"movie4k":{"dest":"/b"},"series":{"dest":"/c"},
		"docu_movie":{"dest":"/d"},"docu_series":{"dest":"/e"}}}`), 0o644)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Telegram.Token != "abc" {
		t.Error("Token aus Env nicht übernommen")
	}
}

func TestMigrateOldConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(p, []byte(`{"ftp":{"skip_dirs":["sample","proof"],"skip_files":["*.nzb"]},"subs":{"keep":["german"]}}`), 0o644)
	c, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	j := strings.Join(c.FTP.SkipDirs, ",") + "|" + strings.Join(c.FTP.SkipFiles, ",")
	if !strings.Contains(j, "extras") || !strings.Contains(j, "*.nfo") || c.FTP.ArchiveRoot != "/_ARCHIVE" || !c.Subs.ForcedOnly || c.Version != 3 {
		t.Fatalf("Migration: %s %q %+v %d", j, c.FTP.ArchiveRoot, c.Subs, c.Version)
	}
}
