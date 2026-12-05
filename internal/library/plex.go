package library

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"media-watcher/internal/release"
)

// Plex-Abgleich: alle Filme und Episoden aus den Film- und Serien-Bibliotheken
// landen in mw_library (mit IMDb-ID, soweit Plex sie kennt).

type plexGuid struct {
	ID string `json:"id"`
}

type plexMedia struct {
	ID              int    `json:"id"`
	VideoResolution string `json:"videoResolution"`
	Part            []struct {
		File string `json:"file"`
	} `json:"Part"`
}

type plexMeta struct {
	RatingKey            string `json:"ratingKey"`
	Title                string `json:"title"`
	OriginalTitle        string `json:"originalTitle"`
	Year                 int    `json:"year"`
	GrandparentRatingKey string `json:"grandparentRatingKey"`
	GrandparentTitle     string `json:"grandparentTitle"`
	ParentIndex          int    `json:"parentIndex"`
	Index                int    `json:"index"`
	// Plex liefert "guid" (String, plex://…) UND "Guid" (Liste mit imdb://…). Go ordnet
	// JSON-Schlüssel ohne Groß/Klein zu – ohne eigenes Feld landet der String in Guid.
	PlexGUID string      `json:"guid"`
	Guid     []plexGuid  `json:"Guid"`
	Media    []plexMedia `json:"Media"`
}

type plexContainer struct {
	MediaContainer struct {
		Size      int        `json:"size"`
		TotalSize int        `json:"totalSize"`
		Directory []plexDir  `json:"Directory"`
		Metadata  []plexMeta `json:"Metadata"`
	} `json:"MediaContainer"`
}

type plexDir struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

func (l *Library) plexGet(ctx context.Context, p string, q url.Values, start, size int) (*plexContainer, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if q == nil {
		q = url.Values{}
	}
	if size > 0 {
		q.Set("X-Plex-Container-Start", strconv.Itoa(start))
		q.Set("X-Plex-Container-Size", strconv.Itoa(size))
	}
	u := strings.TrimSuffix(l.cfg.PlexURL, "/") + p + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Token", l.cfg.PlexToken)
	req.Header.Set("X-Plex-Client-Identifier", "media-watcher")
	resp, err := l.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("Plex: Token ungültig (HTTP 401)")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Plex %s: HTTP %d", p, resp.StatusCode)
	}
	var c plexContainer
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
		return nil, fmt.Errorf("Plex %s: %w", p, err)
	}
	return &c, nil
}

// plexAll holt alle Einträge seitenweise.
func (l *Library) plexAll(ctx context.Context, p string, q url.Values) ([]plexMeta, error) {
	const page = 1000
	var out []plexMeta
	for start := 0; ; start += page {
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		c, err := l.plexGet(ctx, p, qq, start, page)
		if err != nil {
			return nil, err
		}
		out = append(out, c.MediaContainer.Metadata...)
		n := len(c.MediaContainer.Metadata)
		if n < page || (c.MediaContainer.TotalSize > 0 && len(out) >= c.MediaContainer.TotalSize) {
			return out, nil
		}
	}
}

func imdbGuid(g []plexGuid) string {
	for _, x := range g {
		if strings.HasPrefix(x.ID, "imdb://") {
			return strings.ToLower(strings.TrimPrefix(x.ID, "imdb://"))
		}
	}
	return ""
}

// sourceOf erkennt die Quelle aus Dateiname oder Ordner (FileBot benennt meist um –
// dann bleibt sie leer und zählt als rules.unknown_source).
func sourceOf(file string) string {
	if file == "" {
		return ""
	}
	if s := release.Parse(strings.TrimSuffix(path.Base(file), path.Ext(file))).Source; s != "" {
		return s
	}
	return release.Parse(path.Base(path.Dir(file))).Source
}

func isUHD(res string) bool { return res == "4k" || res == "2160" }

func (l *Library) syncPlex(ctx context.Context) error {
	l.setStatus(func(s *Status) { s.PlexRunning, s.PlexErr = true, "" })
	movies, eps, err := l.doSyncPlex(ctx)
	l.setStatus(func(s *Status) {
		s.PlexRunning = false
		if err != nil {
			s.PlexErr = err.Error()
		} else {
			s.PlexLast, s.PlexMovies, s.PlexEpisodes = time.Now(), movies, eps
		}
	})
	return err
}

func (l *Library) doSyncPlex(ctx context.Context) (int, int, error) {
	secs, err := l.plexGet(ctx, "/library/sections", nil, 0, 0)
	if err != nil {
		return 0, 0, err
	}
	if _, err := l.db.Exec(ctx, "DROP TABLE IF EXISTS mw_library_new"); err != nil {
		return 0, 0, err
	}
	if _, err := l.db.Exec(ctx, libraryDDL("mw_library_new")); err != nil {
		return 0, 0, err
	}
	fail := func(err error) (int, int, error) {
		_, _ = l.db.Exec(context.Background(), "DROP TABLE IF EXISTS mw_library_new")
		return 0, 0, err
	}
	b := l.newBatch("INSERT INTO mw_library_new (kind, tconst, title, norm, norm_orig, year, season, episode, source, uhd, plex_key, section, path)")
	movies, eps := 0, 0
	for _, d := range secs.MediaContainer.Directory {
		switch d.Type {
		case "movie":
			items, err := l.plexAll(ctx, "/library/sections/"+d.Key+"/all", url.Values{"includeGuids": {"1"}})
			if err != nil {
				return fail(err)
			}
			for _, m := range items {
				no := ""
				if m.OriginalTitle != "" && m.OriginalTitle != m.Title {
					no = release.Normalize(m.OriginalTitle)
				}
				medias := m.Media
				if len(medias) == 0 {
					medias = []plexMedia{{}}
				}
				for _, md := range medias {
					file := ""
					if len(md.Part) > 0 {
						file = md.Part[0].File
					}
					if err := b.add(ctx, "movie", nullStr(imdbGuid(m.Guid)), trunc(m.Title, 512), trunc(release.Normalize(m.Title), 255),
						trunc(no, 255), nullInt(m.Year), 0, 0, sourceOf(file), isUHD(md.VideoResolution),
						m.RatingKey+"/"+strconv.Itoa(md.ID), trunc(d.Title, 128), trunc(file, 1024)); err != nil {
						return fail(err)
					}
				}
				movies++
			}
		case "show":
			shows, err := l.plexAll(ctx, "/library/sections/"+d.Key+"/all", url.Values{"type": {"2"}, "includeGuids": {"1"}})
			if err != nil {
				return fail(err)
			}
			byKey := map[string]plexMeta{}
			for _, s := range shows {
				byKey[s.RatingKey] = s
			}
			items, err := l.plexAll(ctx, "/library/sections/"+d.Key+"/all", url.Values{"type": {"4"}})
			if err != nil {
				return fail(err)
			}
			for _, e := range items {
				show := byKey[e.GrandparentRatingKey]
				title := show.Title
				if title == "" {
					title = e.GrandparentTitle
				}
				no := ""
				if show.OriginalTitle != "" && show.OriginalTitle != title {
					no = release.Normalize(show.OriginalTitle)
				}
				var md plexMedia
				if len(e.Media) > 0 {
					md = e.Media[0]
				}
				file := ""
				if len(md.Part) > 0 {
					file = md.Part[0].File
				}
				if err := b.add(ctx, "episode", nullStr(imdbGuid(show.Guid)), trunc(title, 512), trunc(release.Normalize(title), 255),
					trunc(no, 255), nullInt(show.Year), e.ParentIndex, e.Index, sourceOf(file), isUHD(md.VideoResolution),
					e.RatingKey, trunc(d.Title, 128), trunc(file, 1024)); err != nil {
					return fail(err)
				}
				eps++
			}
		}
	}
	if err := b.flush(ctx); err != nil {
		return fail(err)
	}
	if movies+eps == 0 {
		return fail(fmt.Errorf("Plex lieferte keine Filme/Episoden – Bestand bleibt unverändert"))
	}
	if err := l.swap(ctx, "mw_library"); err != nil {
		return fail(err)
	}
	l.log.Info("Plex-Abgleich", "filme", movies, "episoden", eps)
	return movies, eps, nil
}
