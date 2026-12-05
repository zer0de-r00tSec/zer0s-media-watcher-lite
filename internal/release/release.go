// Package release zerlegt Scene-Release-Namen in die Teile, die für den Bestand
// zählen: Titel, Jahr, Staffel/Episode, Quelle (WEB/BluRay …), Auflösung, REPACK/PROPER.
package release

import (
	"regexp"
	"strconv"
	"strings"
)

// Quellen, aufsteigend nach Qualität. Unknown = nicht erkannt.
const (
	Unknown = ""
	DVD     = "dvd"
	HDTV    = "hdtv"
	WEB     = "web"
	BluRay  = "bluray"
)

// Rank ordnet Quellen: höher = besser. Unbekannt ist 0.
func Rank(src string) int {
	switch src {
	case DVD:
		return 1
	case HDTV:
		return 2
	case WEB:
		return 3
	case BluRay:
		return 4
	}
	return 0
}

type Info struct {
	Name    string
	Title   string // so wie im Namen, Wörter mit Leerzeichen
	Norm    string // normalisiert für Vergleiche (siehe Normalize)
	Year    int
	Series  bool
	Season  int // 0 = keine Staffel erkannt
	Episode int // 0 = ganze Staffel (Pack)
	Source  string
	Res     string // 2160p | 1080p | 720p | sd
	UHD     bool
	Repack  bool
	Proper  bool
	Group   string
}

var (
	splitRe   = regexp.MustCompile(`[._ ]+`)
	yearRe    = regexp.MustCompile(`^(19[2-9]\d|20[0-4]\d)$`)
	sxeRe     = regexp.MustCompile(`(?i)^S(\d{1,2})E(\d{1,3})(?:-?E\d{1,3})*$`)
	sOnlyRe   = regexp.MustCompile(`(?i)^S(\d{1,2})$`)
	xRe       = regexp.MustCompile(`(?i)^(\d{1,2})x(\d{2,3})$`)
	staffelRe = regexp.MustCompile(`(?i)^(?:staffel|season)(\d{1,2})?$`)
	resRe     = regexp.MustCompile(`(?i)^(2160|1080|720|576|480)[pi]$`)
)

// Wörter, ab denen kein Titel mehr kommt.
var tagWords = map[string]bool{
	"german": true, "dl": true, "ml": true, "dubbed": true, "ac3": true, "dts": true, "eac3": true,
	"web": true, "webrip": true, "webdl": true, "web-dl": true, "bluray": true, "bdrip": true, "bd": true,
	"hdtv": true, "dvdrip": true, "dvd": true, "uhd": true, "hdr": true, "dv": true, "x264": true,
	"x265": true, "h264": true, "h265": true, "hevc": true, "avc": true, "remux": true, "repack": true,
	"proper": true, "rerip": true, "internal": true, "readnfo": true, "complete": true, "extended": true,
	"uncut": true, "unrated": true, "remastered": true, "dc": true, "theatrical": true, "subbed": true,
	"doku": true, "docu": true, "multi": true, "limited": true, "custom": true,
}

// Parse zerlegt einen Release-Namen.
func Parse(name string) Info {
	in := Info{Name: name}
	base := name
	if i := strings.LastIndex(name, "-"); i > 0 && i < len(name)-1 && !strings.ContainsAny(name[i+1:], "._ ") {
		in.Group = name[i+1:]
		base = name[:i]
	}
	toks := splitRe.Split(base, -1)
	var title []string
	titleDone := false
	for i, t := range toks {
		lt := strings.ToLower(t)
		// Unterteile wie WEB-DL einzeln prüfen
		parts := strings.Split(lt, "-")
		stop := false
		switch {
		case i > 0 && yearRe.MatchString(t) && in.Year == 0 && !in.Series:
			in.Year, _ = strconv.Atoi(t)
			stop = true
		case sxeRe.MatchString(t):
			m := sxeRe.FindStringSubmatch(t)
			in.Series = true
			in.Season, _ = strconv.Atoi(m[1])
			in.Episode, _ = strconv.Atoi(m[2])
			stop = true
		case sOnlyRe.MatchString(t):
			m := sOnlyRe.FindStringSubmatch(t)
			in.Series = true
			in.Season, _ = strconv.Atoi(m[1])
			stop = true
		case xRe.MatchString(t) && i > 0:
			m := xRe.FindStringSubmatch(t)
			in.Series = true
			in.Season, _ = strconv.Atoi(m[1])
			in.Episode, _ = strconv.Atoi(m[2])
			stop = true
		case staffelRe.MatchString(t) && i > 0:
			in.Series = true
			if m := staffelRe.FindStringSubmatch(t); m[1] != "" {
				in.Season, _ = strconv.Atoi(m[1])
			} else if i+1 < len(toks) {
				if n, err := strconv.Atoi(toks[i+1]); err == nil && n < 100 {
					in.Season = n
				}
			}
			stop = true
		case resRe.MatchString(t):
			stop = true
		case i > 0 && tagWords[lt]:
			stop = true
		}
		for _, p := range parts {
			switch p {
			case "web", "webrip", "webdl", "amzn", "nf", "dsnp", "atvp", "hmax":
				if p == "web" || p == "webrip" || p == "webdl" {
					in.Source = maxSource(in.Source, WEB)
				}
			case "bluray", "bdrip", "bd", "brrip", "bd25", "bd50":
				in.Source = maxSource(in.Source, BluRay)
			case "hdtv":
				in.Source = maxSource(in.Source, HDTV)
			case "dvdrip", "dvd", "dvd5", "dvd9":
				in.Source = maxSource(in.Source, DVD)
			case "repack", "rerip":
				in.Repack = true
			case "proper":
				in.Proper = true
			case "uhd":
				in.UHD = true
			}
		}
		if m := resRe.FindStringSubmatch(t); m != nil {
			switch m[1] {
			case "2160":
				in.Res, in.UHD = "2160p", true
			case "1080":
				in.Res = "1080p"
			case "720":
				in.Res = "720p"
			default:
				in.Res = "sd"
			}
		}
		if !titleDone {
			if stop {
				titleDone = true
			} else {
				title = append(title, t)
			}
		}
	}
	// Staffel-Pack: "Staffel 2" o.ä. ohne Episode
	in.Title = strings.Join(title, " ")
	in.Norm = Normalize(in.Title)
	return in
}

func maxSource(a, b string) string {
	if Rank(b) > Rank(a) {
		return b
	}
	return a
}

var umlaut = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "&", " and ", "+", " and ")

// Normalize macht Titel vergleichbar: klein, Umlaute ausgeschrieben, nur Buchstaben
// und Ziffern, Wörter mit einem Leerzeichen getrennt. "Die Ärzte: Live!" → "die aerzte live"
func Normalize(s string) string {
	s = umlaut.Replace(strings.ToLower(s))
	var b strings.Builder
	space := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			space = false
		} else {
			space = true
		}
	}
	return b.String()
}

var imdbRe = regexp.MustCompile(`(?i)imdb\.[a-z.]+/(?:[a-z]{2}/)?title/(tt\d{7,9})|\b(tt\d{7,9})\b`)

// IMDbID sucht die erste IMDb-ID (tt1234567) in einem Text, z.B. einer NFO.
func IMDbID(text string) string {
	m := imdbRe.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return strings.ToLower(m[1])
	}
	return strings.ToLower(m[2])
}
