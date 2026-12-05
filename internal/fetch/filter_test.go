package fetch

import (
	"regexp"
	"testing"
	"time"
)

func TestFTPRushFilter(t *testing.T) {
	now := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	f, err := ParseFilter(`var %AllowFilterMovies = /(?i)(?=.*german)(?=.*202[0-9])(?=.*bluray)/`, now)
	if err != nil {
		t.Fatal(err)
	}
	ok := []string{"Movie.2024.German.DL.1080p.BluRay.x264-GRP", "movie.2021.GERMAN.720p.bluray.x264-grp"}
	no := []string{"Movie.2024.German.DL.1080p.WEB.h264-GRP", "Movie.2019.German.1080p.BluRay.x264-GRP",
		"Movie.2024.1080p.BluRay.x264-GRP"}
	for _, n := range ok {
		if !f.Match(n) {
			t.Errorf("sollte passen: %s", n)
		}
	}
	for _, n := range no {
		if f.Match(n) {
			t.Errorf("sollte nicht passen: %s", n)
		}
	}
}

func TestFilterVariants(t *testing.T) {
	now := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		filter, name string
		want         bool
	}{
		{`/(?i)(?=.*german)(?=.*[._-](bluray|web)[._-])(?!.*subbed)/`, "X.2025.German.DL.1080p.WEB.h264-GRP", true},
		{`/(?i)(?=.*german)(?=.*[._-](bluray|web)[._-])(?!.*subbed)/`, "X.2025.German.Subbed.1080p.WEB.h264-GRP", false},
		{`/(?i)(?=.*german)(?=.*[._-](bluray|web)[._-])(?!.*subbed)/`, "Spiderweb.2025.German.HDTV-GRP", false},
		{`/(?=.*german)(?=.*{YEAR})/i`, "X.2026.GERMAN.1080p-GRP", true},
		{`/(?=.*german)(?=.*{YEAR})/i`, "X.2025.GERMAN.1080p-GRP", false},
		{`(?i)german.*2160p`, "X.2025.German.DL.2160p.UHD-GRP", true},
		{`/(?i)(?=.*german)\.1080p\./`, "X.2025.German.1080p.WEB-GRP", true},
	}
	for _, c := range cases {
		f, err := ParseFilter(c.filter, now)
		if err != nil {
			t.Fatalf("%s: %v", c.filter, err)
		}
		if got := f.Match(c.name); got != c.want {
			t.Errorf("%s / %s: %v, erwartet %v", c.filter, c.name, got, c.want)
		}
	}
	if _, err := ParseFilter(`/(?i)german(?=.*x)/`, now); err == nil {
		t.Error("Lookahead mitten im Ausdruck sollte einen Fehler liefern")
	}
}

func TestRuleExclude(t *testing.T) {
	f, _ := ParseFilter(`/(?i)(?=.*german)/`, time.Now())
	r := Rule{Allow: []*Filter{f}, Exclude: []*regexp.Regexp{regexp.MustCompile(`(?i)[._-]COMPLETE[._-]BLURAY`)}}
	if r.Match("X.2025.German.COMPLETE.BLURAY-GRP") || !r.Match("X.2025.German.1080p.BluRay-GRP") {
		t.Fatal("Exclude greift nicht")
	}
}
