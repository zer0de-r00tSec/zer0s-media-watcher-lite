// Package classify erkennt aus einem Scene-Release-Namen die Art des Inhalts.
package classify

import "regexp"

type Kind string

const (
	Movie       Kind = "movie"
	Movie4K     Kind = "movie4k"
	Series      Kind = "series"
	DocuMovie   Kind = "docu_movie"
	DocuSeries  Kind = "docu_series"
	AnimeMovie  Kind = "anime_movie"
	AnimeSeries Kind = "anime_series"
)

// Trenner in Release-Namen: Punkt, Unterstrich, Bindestrich, Leerzeichen
const sep = `(?:^|[._\- ])`
const end = `(?:[._\- ]|$)`

var (
	seriesRe = regexp.MustCompile(`(?i)` + sep + `(?:` +
		`S\d{1,2}E\d{1,3}` + // S01E02
		`|S\d{1,2}` + end + // S01 (Staffelpack)
		`|\d{1,2}x\d{2}` + end + // 1x02
		`|E\d{2,3}` + end + // E01
		`|Season[._\- ]?\d+` +
		`|Staffel[._\- ]?\d+` +
		`|Folge[._\- ]?\d+` +
		`|Complete[._\- ]Series` +
		`|(?:19|20)\d{2}[._\-]\d{2}[._\-]\d{2}` + end + // datierte Sendungen
		`)`)
	docuRe  = regexp.MustCompile(`(?i)` + sep + `(?:DOKU|DOCU|DOKUMENTATION|DOCUMENTARY|DOKUSERIE|DOCUSERIES|DOKUREIHE)` + end)
	animeRe = regexp.MustCompile(`(?i)` + sep + `ANIME` + end)
	uhdRe   = regexp.MustCompile(`(?i)` + sep + `(?:2160p|UHD|4K)` + end)
)

// Result enthält die erkannten Merkmale.
type Result struct {
	Kind   Kind
	Anime  bool
	Series bool
	Docu   bool
	UHD    bool
}

// Hints kommen aus dem Section-Ordner: viele Doku-Releases tragen kein DOKU-Tag,
// und manche 4K-Releases kein 2160p im Namen.
type Hints struct {
	Docu bool
	UHD  bool
}

// Detect klassifiziert einen Release-Namen.
func Detect(name string, h Hints) Result {
	r := Result{
		Series: seriesRe.MatchString(name),
		Docu:   h.Docu || docuRe.MatchString(name),
		UHD:    h.UHD || uhdRe.MatchString(name),
		Anime:  animeRe.MatchString(name),
	}
	switch {
	case r.Anime && r.Series:
		r.Kind = AnimeSeries
	case r.Anime:
		r.Kind = AnimeMovie
	case r.Docu && r.Series:
		r.Kind = DocuSeries
	case r.Docu:
		r.Kind = DocuMovie
	case r.Series:
		r.Kind = Series
	case r.UHD:
		r.Kind = Movie4K
	default:
		r.Kind = Movie
	}
	return r
}
