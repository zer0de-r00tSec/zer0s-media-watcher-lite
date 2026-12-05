package library

import (
	"strings"
	"testing"

	"media-watcher/internal/release"
)

var rules = Rules{MinRating: 6, MinVotes: 500, Unrated: "grab", ExcludeGenres: []string{"Horror"},
	SeriesFromS01: true, UnknownSource: release.BluRay}

func cand(name string, t *Title, known bool) Candidate {
	return Candidate{Rel: release.Parse(name), Title: t, SeriesKnown: known}
}

var good = &Title{TConst: "tt1", Type: "movie", Name: "X", Rating: 7.5, Votes: 10000, Genres: []string{"Drama"}}

func TestDecideMovies(t *testing.T) {
	web := Holding{From: "download", Name: "X.2023.German.1080p.WEB.h264-A", Source: release.WEB}
	bd := Holding{From: "download", Name: "X.2023.German.1080p.BluRay.x264-B", Source: release.BluRay}
	plexUnknown := Holding{From: "plex", Name: "X (2023)"}
	cases := []struct {
		desc   string
		name   string
		title  *Title
		have   []Holding
		action string
		reason string
	}{
		{"neu", "X.2023.German.1080p.WEB.h264-A", good, nil, Grab, "neu"},
		{"WEB vorhanden, BluRay kommt", "X.2023.German.1080p.BluRay.x264-B", good, []Holding{web}, Upgrade, "Upgrade WEB → BluRay"},
		{"BluRay vorhanden, WEB kommt", "X.2023.German.1080p.WEB.h264-C", good, []Holding{bd}, Skip, "Dupe: BluRay"},
		{"WEB vorhanden, WEB kommt", "X.2023.German.1080p.WEB.h264-C", good, []Holding{web}, Skip, "Dupe: WEB"},
		{"PROPER zählt als Dupe", "X.2023.German.PROPER.1080p.WEB.h264-C", good, []Holding{web}, Skip, "Dupe"},
		{"REPACK derselben Quelle", "X.2023.German.REPACK.1080p.WEB.h264-A", good, []Holding{web}, Repack, "REPACK ersetzt"},
		{"REPACK WEB bei BluRay", "X.2023.German.REPACK.1080p.WEB.h264-A", good, []Holding{bd}, Skip, "Dupe"},
		{"REPACK schon geladen", "X.2023.German.REPACK.1080p.WEB.h264-A", good,
			[]Holding{{From: "download", Name: "r", Source: release.WEB, Repack: true}}, Skip, "REPACK schon"},
		{"4K ist extra", "X.2023.German.DL.2160p.UHD.BluRay.x265-U", good, []Holding{bd}, Grab, "neu"},
		{"Plex ohne Quelle = BluRay", "X.2023.German.1080p.BluRay.x264-B", good, []Holding{plexUnknown}, Skip, "Dupe: BluRay"},
		{"Download-Historie schlägt Plex ohne Quelle", "X.2023.German.1080p.BluRay.x264-B", good,
			[]Holding{plexUnknown, web}, Upgrade, "Upgrade"},
		{"Rating zu niedrig", "X.2023.German.1080p.WEB.h264-A", &Title{Rating: 4.2, Votes: 9000}, nil, Skip, "IMDb 4.2 unter 6.0"},
		{"Genre aus", "X.2023.German.1080p.WEB.h264-A", &Title{Rating: 8, Votes: 9000, Genres: []string{"Horror", "Drama"}}, nil, Skip, "Genre Horror"},
		{"wenige Stimmen: durchlassen", "X.2023.German.1080p.WEB.h264-A", &Title{Rating: 3, Votes: 12}, nil, Grab, "neu"},
		{"ohne IMDb: durchlassen", "X.2023.German.1080p.WEB.h264-A", nil, nil, Grab, "neu"},
	}
	for _, c := range cases {
		v := Decide(cand(c.name, c.title, false), c.have, rules)
		if v.Action != c.action || !strings.Contains(v.Reason, c.reason) {
			t.Errorf("%s: %s / %q, erwartet %s / %q", c.desc, v.Action, v.Reason, c.action, c.reason)
		}
	}
	strict := rules
	strict.Unrated = "skip"
	if v := Decide(cand("X.2023.German.1080p.WEB.h264-A", nil, false), nil, strict); v.Action != Skip {
		t.Errorf("unrated=skip ohne IMDb: %+v", v)
	}
	if v := Decide(cand("X.2023.German.1080p.WEB.h264-A", &Title{Rating: 9, Votes: 40}, false), nil, strict); v.Action != Skip {
		t.Errorf("unrated=skip mit wenigen Stimmen: %+v", v)
	}
}

func TestDecideSeries(t *testing.T) {
	// neue Serie: nur ab S01E01 bzw. S01-Pack
	v := Decide(cand("Show.S01E01.German.1080p.WEB.h264-A", good, false), nil, rules)
	if v.Action != Grab || !v.Follow {
		t.Errorf("S01E01 neu: %+v", v)
	}
	v = Decide(cand("Show.S01.German.1080p.BluRay.x264-A", good, false), nil, rules)
	if v.Action != Grab || !v.Follow {
		t.Errorf("S01-Pack neu: %+v", v)
	}
	for _, n := range []string{"Show.S03E01.German.1080p.WEB.h264-A", "Show.S01E05.German.1080p.WEB.h264-A"} {
		if v := Decide(cand(n, good, false), nil, rules); v.Action != Skip || !strings.Contains(v.Reason, "neue Serie") {
			t.Errorf("%s: %+v", n, v)
		}
	}
	// neue Serie mit schlechtem Rating
	if v := Decide(cand("Show.S01E01.German.1080p.WEB.h264-A", &Title{Rating: 3, Votes: 5000}, false), nil, rules); v.Action != Skip {
		t.Errorf("schlechte neue Serie: %+v", v)
	}
	// verfolgte Serie: Rating egal, S03 wird geladen
	if v := Decide(cand("Show.S03E04.German.1080p.WEB.h264-A", &Title{Rating: 3, Votes: 5000}, true), nil, rules); v.Action != Grab || v.Follow {
		t.Errorf("verfolgte Serie: %+v", v)
	}
	// Staffel-Pack als BluRay ersetzt WEB-Episoden
	have := []Holding{{From: "download", Name: "Show.S02E01…WEB", Source: release.WEB, Season: 2, Episode: 1}}
	if v := Decide(cand("Show.S02.German.1080p.BluRay.x264-B", good, true), have, rules); v.Action != Upgrade {
		t.Errorf("Pack-Upgrade: %+v", v)
	}
	// WEB-Episode, wenn BluRay-Pack da ist
	have = []Holding{{From: "download", Name: "Show.S02…BluRay", Source: release.BluRay, Season: 2}}
	if v := Decide(cand("Show.S02E03.German.1080p.WEB.h264-A", good, true), have, rules); v.Action != Skip {
		t.Errorf("Episode bei BluRay-Pack: %+v", v)
	}
	// ohne S01-Regel wird alles geladen
	free := rules
	free.SeriesFromS01 = false
	if v := Decide(cand("Show.S05E01.German.1080p.WEB.h264-A", good, false), nil, free); v.Action != Grab {
		t.Errorf("ohne S01-Regel: %+v", v)
	}
}

func TestDecideAllowGenres(t *testing.T) {
	r := rules
	r.MinRating, r.MinVotes = 0, 0
	r.AllowGenres = []string{"Sci-Fi", "Thriller"}
	scifi := &Title{Rating: 7, Votes: 9000, Genres: []string{"Action", "Sci-Fi"}}
	drama := &Title{Rating: 9, Votes: 9000, Genres: []string{"Drama"}}
	unbekannt := &Title{TConst: "tt9"}
	name := "X.2023.German.1080p.WEB.h264-A"
	if v := Decide(cand(name, scifi, false), nil, r); v.Action != Grab {
		t.Errorf("Sci-Fi: %+v", v)
	}
	if v := Decide(cand(name, drama, false), nil, r); v.Action != Skip || !strings.Contains(v.Reason, "nicht erlaubt") {
		t.Errorf("Drama: %+v", v)
	}
	// ohne Genre-Daten: entscheidet „ohne IMDb-Daten“
	if v := Decide(cand(name, unbekannt, false), nil, r); v.Action != Grab {
		t.Errorf("unbekannt, unrated=grab: %+v", v)
	}
	r.Unrated = "skip"
	if v := Decide(cand(name, unbekannt, false), nil, r); v.Action != Skip {
		t.Errorf("unbekannt, unrated=skip: %+v", v)
	}
	if v := Decide(cand(name, nil, false), nil, r); v.Action != Skip {
		t.Errorf("keine Daten, unrated=skip: %+v", v)
	}
	// neue Serie: Erlaubt-Liste gilt beim Einstieg
	if v := Decide(cand("Show.S01E01.German.1080p.WEB.h264-A", drama, false), nil, r); v.Action != Skip {
		t.Errorf("neue Drama-Serie: %+v", v)
	}
}

func TestDecideSeriesList(t *testing.T) {
	r := rules
	r.SeriesAllowOnly = true
	r.AllowGenres = []string{"Sci-Fi"}
	listed := Candidate{Rel: release.Parse("Show.S03E04.German.1080p.WEB.h264-A"), Title: &Title{Rating: 3, Votes: 9000, Genres: []string{"Drama"}}, SeriesListed: true}
	if v := Decide(listed, nil, r); v.Action != Grab || v.Follow {
		t.Errorf("gelistet, S03, Genre egal: %+v", v)
	}
	// Dupes gelten weiter
	have := []Holding{{From: "plex", Name: "Show", Source: release.BluRay, Season: 3, Episode: 4}}
	if v := Decide(listed, have, r); v.Action != Skip {
		t.Errorf("gelistet, Dupe: %+v", v)
	}
	// nicht gelistet: auch S01E01 und schon in Plex wird übersprungen
	for _, known := range []bool{false, true} {
		c := Candidate{Rel: release.Parse("Neu.S01E01.German.1080p.WEB.h264-A"), Title: good, SeriesKnown: known}
		if v := Decide(c, nil, r); v.Action != Skip || !strings.Contains(v.Reason, "Serien-Liste") {
			t.Errorf("nicht gelistet (bekannt=%v): %+v", known, v)
		}
	}
	// Filme sind von der Serien-Liste nicht betroffen
	if v := Decide(cand("X.2023.German.1080p.WEB.h264-A", &Title{Rating: 7, Votes: 900, Genres: []string{"Sci-Fi"}}, false), nil, r); v.Action != Grab {
		t.Errorf("Film: %+v", v)
	}
}
