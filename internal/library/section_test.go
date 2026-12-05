package library

import (
	"io"
	"log/slog"
	"testing"

	"media-watcher/internal/release"
)

func TestApplyKind(t *testing.T) {
	rel := release.Parse("Some.Show.S02E03.German.1080p.WEB.h264-GRP")
	if m := ApplyKind(rel, KindMovie); m.Series || m.Season != 0 || m.Episode != 0 {
		t.Fatalf("movie: %+v", m)
	}
	if m := ApplyKind(release.Parse("Film.2024.German.1080p.BluRay.x264-GRP"), KindMovie4K); !m.UHD || m.Series {
		t.Fatalf("movie4k: %+v", m)
	}
	if s := ApplyKind(release.Parse("Terra.X.Die.Alpen.German.DOKU.720p.WEB.h264-GRP"), KindSeries); !s.Series {
		t.Fatalf("series: %+v", s)
	}
	if a := ApplyKind(rel, KindAuto); a != rel {
		t.Fatalf("auto verändert: %+v", a)
	}
	if d := ApplyKind(rel, KindDocu); d != rel {
		t.Fatalf("docu verändert: %+v", d)
	}
}

func TestRulesFor(t *testing.T) {
	l := New(Config{
		Rules: Rules{MinRating: 6, Unrated: "skip", AllowGenres: []string{"Sci-Fi"}, SeriesFromS01: true},
		Sections: map[string]SectionRules{
			"Dokus":    {Kind: KindDocu, Rules: Rules{AllowGenres: []string{"Documentary"}}},
			"Filme-4K": {Kind: KindMovie4K, Rules: Rules{MinRating: 6, Unrated: "skip"}},
			"Alles":    {Off: true, Kind: KindAuto},
		},
	}, discard())
	if r := l.rulesFor("Unbekannt"); r.Kind != KindAuto || r.Rules.MinRating != 6 || r.Off {
		t.Fatalf("unbekannte Section: %+v", r)
	}
	d := l.rulesFor("Dokus")
	if d.Rules.Unrated != "skip" || d.Rules.UnknownSource == "" || d.Rules.MinRating != 0 || d.Rules.SeriesFromS01 {
		t.Fatalf("Dokus: %+v", d)
	}
	if !l.rulesFor("Alles").Off {
		t.Fatal("Alles sollte ohne Prüfung sein")
	}
}

// Film-4K-Section: Release ohne 2160p im Namen landet trotzdem in der 4K-Sammlung,
// die 1080p-Fassung im Plex ist dann kein Dupe.
func TestSectionKind4KNoDupe(t *testing.T) {
	rel := release.Parse("Film.2024.German.DL.BluRay.x265-GRP")
	have := []Holding{{From: "plex", Name: "Film (2024)", Source: release.BluRay}}
	r := Rules{UnknownSource: release.BluRay, Unrated: "grab"}
	if v := Decide(Candidate{Rel: rel}, have, r); v.Load() {
		t.Fatalf("ohne Art: erwartet Dupe, bekam %+v", v)
	}
	if v := Decide(Candidate{Rel: ApplyKind(rel, KindMovie4K)}, have, r); v.Action != Grab {
		t.Fatalf("Art movie4k: erwartet grab, bekam %+v", v)
	}
}

// Doku-Section mit eigenen Regeln: nur Documentary, kein S01-Zwang;
// Film-Section mit Sci-Fi-Erlaubt-Liste würde dieselbe Doku ablehnen.
func TestSectionOwnGenres(t *testing.T) {
	rel := release.Parse("Planet.Erde.S03E04.German.DOKU.1080p.WEB.h264-GRP")
	title := &Title{TConst: "tt1", Genres: []string{"Documentary"}, Rating: 8.9, Votes: 5000}
	film := Rules{AllowGenres: []string{"Sci-Fi"}, SeriesFromS01: true, Unrated: "grab"}
	doku := Rules{AllowGenres: []string{"Documentary"}, Unrated: "grab"}
	if v := Decide(Candidate{Rel: rel, Title: title}, nil, film); v.Load() {
		t.Fatalf("globale Regeln: erwartet skip, bekam %+v", v)
	}
	if v := Decide(Candidate{Rel: rel, Title: title}, nil, doku); !v.Load() {
		t.Fatalf("Doku-Regeln: erwartet grab, bekam %+v", v)
	}
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
