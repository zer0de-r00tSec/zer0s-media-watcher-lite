package release

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		name                string
		title               string
		year, season, ep    int
		series              bool
		src, res            string
		repack, proper, uhd bool
		group               string
	}{
		{"Der.Pate.1972.German.DL.1080p.BluRay.x264-GROUP", "Der Pate", 1972, 0, 0, false, BluRay, "1080p", false, false, false, "GROUP"},
		{"Oppenheimer.2023.German.DL.1080p.WEB.h264-ABC", "Oppenheimer", 2023, 0, 0, false, WEB, "1080p", false, false, false, "ABC"},
		{"Oppenheimer.2023.German.DL.2160p.UHD.BluRay.HDR.x265-XYZ", "Oppenheimer", 2023, 0, 0, false, BluRay, "2160p", false, false, true, "XYZ"},
		{"Movie.2021.German.REPACK.1080p.WEB-DL.h264-G", "Movie", 2021, 0, 0, false, WEB, "1080p", true, false, false, "G"},
		{"Movie.2021.German.PROPER.1080p.WEBRip.x264-G", "Movie", 2021, 0, 0, false, WEB, "1080p", false, true, false, "G"},
		{"The.Last.of.Us.S01E03.German.DL.720p.WEB.h264-TVG", "The Last of Us", 0, 1, 3, true, WEB, "720p", false, false, false, "TVG"},
		{"The.Last.of.Us.S02.German.DL.1080p.BluRay.x264-TVG", "The Last of Us", 0, 2, 0, true, BluRay, "1080p", false, false, false, "TVG"},
		{"Dark.Staffel.2.German.720p.HDTV.x264-X", "Dark", 0, 2, 0, true, HDTV, "720p", false, false, false, "X"},
		{"Doctor.Who.2023.S01E01.German.DL.1080p.WEB.h264-Y", "Doctor Who", 2023, 1, 1, true, WEB, "1080p", false, false, false, "Y"},
		{"2012.2009.German.DL.1080p.BluRay.x264-Z", "2012", 2009, 0, 0, false, BluRay, "1080p", false, false, false, "Z"},
		{"Terra.X.S01E01E02.German.DOKU.720p.WEB.x264-D", "Terra X", 0, 1, 1, true, WEB, "720p", false, false, false, "D"},
	}
	for _, c := range cases {
		in := Parse(c.name)
		if in.Title != c.title || in.Year != c.year || in.Season != c.season || in.Episode != c.ep ||
			in.Series != c.series || in.Source != c.src || in.Res != c.res || in.Repack != c.repack ||
			in.Proper != c.proper || in.UHD != c.uhd || in.Group != c.group {
			t.Errorf("%s:\n got %+v", c.name, in)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Die Ärzte: Live!":    "die aerzte live",
		"Die.Aerzte.Live":     "die aerzte live",
		"Fast & Furious":      "fast and furious",
		"  Spider-Man  ":      "spider man",
		"Grüße aus Fukushima": "gruesse aus fukushima",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIMDbID(t *testing.T) {
	for in, want := range map[string]string{
		"Link: https://www.imdb.com/title/tt15398776/":   "tt15398776",
		"imdb.de/title/tt0068646 ":                       "tt0068646",
		"http://www.imdb.com/de/title/tt1234567/?ref_=x": "tt1234567",
		"IMDB.......: tt0903747":                         "tt0903747",
		"kein link hier":                                 "",
	} {
		if got := IMDbID(in); got != want {
			t.Errorf("IMDbID(%q) = %q, want %q", in, got, want)
		}
	}
}
