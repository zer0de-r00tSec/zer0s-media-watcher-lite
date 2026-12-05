package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRulesFor(t *testing.T) {
	c := Default()
	c.Library.MinRating, c.Library.Unrated, c.Library.AllowGenres = 6.5, "skip", []string{"Sci-Fi"}
	c.Library.Sections = map[string]SectionRules{
		"Dokus":    {Mode: RulesOwn, Kind: KindDocu, AllowGenres: []string{"Documentary"}},
		"Filme-4K": {Mode: RulesGlobal, Kind: KindMovie4K},
		"Serien":   {Mode: RulesOff},
	}
	if r := c.Library.RulesFor("Filme"); r.Mode != RulesGlobal || r.Kind != KindAuto || r.MinRating != 6.5 {
		t.Fatalf("Filme: %+v", r)
	}
	d := c.Library.RulesFor("Dokus")
	if d.Mode != RulesOwn || d.MinRating != 0 || d.Unrated != "skip" || d.AllowGenres[0] != "Documentary" {
		t.Fatalf("Dokus: %+v", d)
	}
	if r := c.Library.RulesFor("Filme-4K"); r.Kind != KindMovie4K || r.AllowGenres[0] != "Sci-Fi" {
		t.Fatalf("Filme-4K: %+v", r)
	}
	if r := c.Library.RulesFor("Serien"); r.Mode != RulesOff || r.Kind != KindAuto {
		t.Fatalf("Serien: %+v", r)
	}
}

func TestSectionKindFromProfile(t *testing.T) {
	c := Default()
	if k := c.SectionKind("Filme-4K"); k != KindMovie4K {
		t.Fatalf("Filme-4K über Profil: %s", k)
	}
	if k := c.SectionKind("Filme"); k != KindAuto {
		t.Fatalf("Filme: %s", k)
	}
	c.Process.Enabled = false
	if k := c.SectionKind("Filme-4K"); k != KindAuto {
		t.Fatalf("ohne Verarbeitung kein Profil: %s", k)
	}
	c.Library.Sections = map[string]SectionRules{"Filme-4K": {Kind: KindMovie4K}}
	if k := c.SectionKind("Filme-4K"); k != KindMovie4K {
		t.Fatalf("explizit: %s", k)
	}
}

func TestValidateSectionRules(t *testing.T) {
	c := Default()
	c.FTP.Enabled, c.FTP.Host, c.FTP.User, c.FTP.Password = true, "h", "u", "p"
	c.Library.Sections = map[string]SectionRules{"Dokus": {Mode: "eigen"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("erwartet mode-Fehler, bekam %v", err)
	}
	c.Library.Sections = map[string]SectionRules{"Dokus": {Mode: RulesOwn, Kind: "film"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "kind") {
		t.Fatalf("erwartet kind-Fehler, bekam %v", err)
	}
	c.Library.Sections = map[string]SectionRules{"Gibtsnicht": {Mode: RulesOff}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(c.Warnings) == 0 || !strings.Contains(strings.Join(c.Warnings, " "), "Gibtsnicht") {
		t.Fatalf("Hinweis fehlt: %v", c.Warnings)
	}
}

func TestSectionRulesRoundTrip(t *testing.T) {
	c := Default()
	c.Library.Sections = map[string]SectionRules{
		"Dokus": {Mode: RulesOwn, Kind: KindDocu, MinRating: 7, AllowGenres: []string{"Documentary", "History"}},
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"Dokus"`) {
		t.Fatalf("nicht gespeichert:\n%s", b)
	}
	got, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	d := got.Library.Sections["Dokus"]
	if d.Mode != RulesOwn || d.MinRating != 7 || len(d.AllowGenres) != 2 {
		t.Fatalf("geladen: %+v", d)
	}
	// alte Dateien ohne library.sections: alles global
	if r := Default().Library.RulesFor("Dokus"); r.Mode != RulesGlobal {
		t.Fatalf("ohne Eintrag: %+v", r)
	}
}
