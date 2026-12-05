package library

import (
	"fmt"
	"strings"

	"media-watcher/internal/release"
)

// Aktionen einer Entscheidung.
const (
	Grab    = "grab"    // neu – laden
	Upgrade = "upgrade" // bessere Quelle als vorhanden – laden und überschreiben
	Repack  = "repack"  // REPACK derselben Quelle – laden und überschreiben
	Skip    = "skip"
)

type Verdict struct {
	Action string
	Reason string
	// Serie ab jetzt verfolgen (neu mit S01 gestartet)
	Follow bool
}

// Overwrite: Zieldateien beim Transfer ersetzen (nur die beste Version bleibt).
func (v Verdict) Overwrite() bool { return v.Action == Upgrade || v.Action == Repack }

// Load: Release wird geladen.
func (v Verdict) Load() bool { return v.Action != Skip }

// Title: Daten aus IMDb (Dataset oder OMDb).
type Title struct {
	TConst string
	Type   string // movie, tvSeries, tvMiniSeries, tvMovie …
	Name   string
	Year   int
	Genres []string
	Rating float64
	Votes  int
}

func (t *Title) String() string {
	if t == nil {
		return "keine IMDb-Daten"
	}
	s := fmt.Sprintf("%s %s", t.TConst, t.Name)
	if t.Year > 0 {
		s += fmt.Sprintf(" (%d)", t.Year)
	}
	if t.Votes > 0 {
		s += fmt.Sprintf(" ★%.1f/%d", t.Rating, t.Votes)
	}
	if len(t.Genres) > 0 {
		s += " " + strings.Join(t.Genres, ",")
	}
	return s
}

// Holding: etwas, das schon da ist (in Plex) oder schon geladen wurde.
type Holding struct {
	From    string // plex | download
	Name    string // Release-Name bzw. Plex-Titel
	Source  string
	UHD     bool
	Repack  bool
	Season  int
	Episode int // 0 = ganze Staffel
}

type Rules struct {
	MinRating     float64
	MinVotes      int
	Unrated       string // grab | skip: Titel ohne IMDb-Daten oder mit zu wenigen Stimmen
	ExcludeGenres []string
	// Erlaubt-Liste: nur Titel mit mindestens einem dieser Genres (leer = alle)
	AllowGenres []string
	// nur Serien von der Serien-Liste (mw_follows) laden – dafür alle Staffeln
	SeriesAllowOnly bool
	SeriesFromS01   bool
	// Plex-Einträge ohne erkennbare Quelle (FileBot benennt um) zählen als diese Quelle.
	UnknownSource string
}

// Candidate: ein angebotenes Release.
type Candidate struct {
	Rel   release.Info
	Title *Title
	// Serie: verfolgt oder schon im Bestand (irgendeine Staffel)
	SeriesKnown bool
	// Serie steht auf der Serien-Liste
	SeriesListed bool
}

// Decide entscheidet über ein Release. have enthält nur Einträge zum selben Titel
// (bei Serien: dieselbe Staffel).
func Decide(c Candidate, have []Holding, r Rules) Verdict {
	rel := c.Rel
	v := Verdict{}

	// 0. Serien-Liste aktiv: nur gelistete Serien, die aber mit allen Staffeln
	listed := rel.Series && r.SeriesAllowOnly
	if listed && !c.SeriesListed {
		return Verdict{Action: Skip, Reason: "Serie nicht auf der Serien-Liste"}
	}

	// 1. Serien: nur verfolgen, was mit S01 beginnt (oder schon da ist)
	newSeries := false
	if rel.Series && !listed && r.SeriesFromS01 && !c.SeriesKnown {
		if rel.Season != 1 || rel.Episode > 1 {
			return Verdict{Action: Skip, Reason: fmt.Sprintf("neue Serie, Einstieg nicht bei S01E01 (%s)", sxe(rel))}
		}
		newSeries = true
	}

	// 2. IMDb-Regeln – bei Serien nur beim Einstieg, laufende Serien werden komplett geladen
	if !listed && (!rel.Series || newSeries || !r.SeriesFromS01) {
		if why := r.ratingProblem(c.Title); why != "" {
			return Verdict{Action: Skip, Reason: why}
		}
	}
	if newSeries {
		v.Follow = true
	}

	// 3. Dupe-Regeln: 4K ist eine eigene Sammlung
	var same []Holding
	hasDownload := false
	for _, h := range have {
		if h.UHD == rel.UHD {
			same = append(same, h)
			if h.From == "download" {
				hasDownload = true
			}
		}
	}
	best, bestName, repackHave := -1, "", false
	newRank := release.Rank(rel.Source)
	for _, h := range same {
		src := h.Source
		if src == "" && h.From == "plex" {
			if hasDownload {
				continue // eigene Download-Historie kennt die Quelle genauer
			}
			src = r.UnknownSource
		}
		rk := release.Rank(src)
		if rk > best {
			best, bestName = rk, h.Name
		}
		if h.Repack && rk == newRank {
			repackHave = true
		}
	}
	if best < 0 {
		v.Action = Grab
		v.Reason = "neu"
		if newSeries {
			v.Reason = "neue Serie ab S01 – wird ab jetzt verfolgt"
		}
		return v
	}
	label := srcLabel(rel.Source)
	switch {
	case rel.Repack && newRank >= best:
		if repackHave {
			return Verdict{Action: Skip, Reason: "Dupe: REPACK schon geladen (" + bestName + ")"}
		}
		v.Action = Repack
		v.Reason = "REPACK ersetzt " + bestName
	case newRank > best:
		v.Action = Upgrade
		v.Reason = fmt.Sprintf("Upgrade %s → %s (%s)", rankLabel(best), label, bestName)
	default:
		return Verdict{Action: Skip, Reason: fmt.Sprintf("Dupe: %s vorhanden (%s)", rankLabel(best), bestName)}
	}
	return v
}

func (r Rules) ratingProblem(t *Title) string {
	strict := r.Unrated == "skip" && (r.MinRating > 0 || r.MinVotes > 0 || len(r.AllowGenres) > 0)
	if t == nil {
		if strict {
			return "keine IMDb-Daten gefunden"
		}
		return ""
	}
	for _, g := range t.Genres {
		for _, ex := range r.ExcludeGenres {
			if strings.EqualFold(strings.TrimSpace(ex), g) {
				return "Genre " + g + " ausgeschlossen"
			}
		}
	}
	if len(r.AllowGenres) > 0 {
		if len(t.Genres) == 0 {
			if strict {
				return "Genre unbekannt (Erlaubt-Liste aktiv)"
			}
		} else if !anyGenre(t.Genres, r.AllowGenres) {
			return "Genre " + strings.Join(t.Genres, ", ") + " nicht erlaubt"
		}
	}
	if t.Votes < r.MinVotes || t.Votes == 0 {
		if r.Unrated == "skip" && (r.MinRating > 0 || r.MinVotes > 0) {
			return fmt.Sprintf("zu wenige IMDb-Stimmen (%d)", t.Votes)
		}
		return ""
	}
	if r.MinRating > 0 && t.Rating < r.MinRating {
		return fmt.Sprintf("IMDb %.1f unter %.1f", t.Rating, r.MinRating)
	}
	return ""
}

func anyGenre(have, allow []string) bool {
	for _, g := range have {
		for _, a := range allow {
			if strings.EqualFold(strings.TrimSpace(a), g) {
				return true
			}
		}
	}
	return false
}

func sxe(r release.Info) string {
	if r.Episode > 0 {
		return fmt.Sprintf("S%02dE%02d", r.Season, r.Episode)
	}
	if r.Season > 0 {
		return fmt.Sprintf("S%02d", r.Season)
	}
	return "ohne Staffel"
}

func srcLabel(s string) string {
	switch s {
	case release.WEB:
		return "WEB"
	case release.BluRay:
		return "BluRay"
	case release.HDTV:
		return "HDTV"
	case release.DVD:
		return "DVD"
	}
	return "unbekannte Quelle"
}

func rankLabel(rk int) string {
	for _, s := range []string{release.DVD, release.HDTV, release.WEB, release.BluRay} {
		if release.Rank(s) == rk {
			return srcLabel(s)
		}
	}
	return "unbekannte Quelle"
}
