package classify

import "testing"

func TestDetect(t *testing.T) {
	cases := []struct {
		name string
		hint Hints
		want Kind
	}{
		{"Movie.Name.2024.German.DL.1080p.BluRay.x264-GRP", Hints{}, Movie},
		{"Movie.Name.2024.German.DL.2160p.UHD.BluRay.HDR.x265-GRP", Hints{}, Movie4K},
		{"Movie.Name.2024.German.4K.WEB.h265-GRP", Hints{}, Movie4K},
		{"Show.Name.S01E02.German.1080p.WEB.h264-GRP", Hints{}, Series},
		{"Show.Name.S03.German.DL.1080p.BluRay.x264-GRP", Hints{}, Series},
		{"Show.Name.2160p.S01E01.German.WEB.h265-GRP", Hints{}, Series},
		{"Terra.X.Die.Alpen.German.DOKU.1080p.WEB.h264-GRP", Hints{}, DocuMovie},
		{"Planet.Erde.S02E03.German.DOKU.720p.HDTV.x264-GRP", Hints{}, DocuSeries},
		{"Universum.Der.Ozean.German.1080p.HDTV.x264-GRP", Hints{Docu: true}, DocuMovie},
		{"ZDF.History.2024.11.20.German.DOKU.720p.HDTV.x264-GRP", Hints{}, DocuSeries},
		{"Die.Sendung.Staffel.2.German.720p.WEB.x264-GRP", Hints{}, Series},
		{"Movie.Name.2024.German.DL.HDR.BluRay.x265-GRP", Hints{UHD: true}, Movie4K},
		{"Show.Name.S01E01.German.HDR.x265-GRP", Hints{UHD: true}, Series},
		{"Gantz.E18.Willkommen.zurueck.German.2004.ANiME.DL.1080p.BluRay.x264-STARS", Hints{}, AnimeSeries},
		{"One.Piece.S01E01.German.ANiME.WEB.h264-GRP", Hints{}, AnimeSeries},
		{"Your.Name.2016.German.DL.ANiME.1080p.BluRay.x264-GRP", Hints{}, AnimeMovie},
		{"Animal.Kingdom.S01E01.German.720p.WEB-GRP", Hints{}, Series},
		// keine Fehltreffer auf Titelbestandteile
		{"Seven.1995.German.DL.1080p.BluRay.x264-GRP", Hints{}, Movie},
		{"E.T.1982.German.DL.1080p.BluRay.x264-GRP", Hints{}, Movie},
		{"Docufan.2020.German.1080p.WEB.x264-GRP", Hints{}, Movie},
		{"Super.8.2011.German.DL.1080p.BluRay.x264-GRP", Hints{}, Movie},
	}
	for _, c := range cases {
		if got := Detect(c.name, c.hint).Kind; got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
