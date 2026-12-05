package library

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"media-watcher/internal/release"
)

// IMDb-Datasets (https://developer.imdb.com/non-commercial-datasets/): für private,
// nicht-kommerzielle Nutzung, täglich aktualisiert. Geladen werden title.ratings
// (Rating, Stimmen) und title.basics (Typ, Titel, Jahr, Genres) – nur Filme und Serien.

var keepTypes = map[string]bool{
	"movie": true, "tvMovie": true, "video": true, "tvSpecial": true,
	"tvSeries": true, "tvMiniSeries": true,
}

func (l *Library) fetchTSV(ctx context.Context, file string, fn func(cols []string) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(l.cfg.IMDbURL, "/")+"/"+file, nil)
	if err != nil {
		return err
	}
	resp, err := l.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", file, resp.StatusCode)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return readTSV(gz, fn)
}

func readTSV(r io.Reader, fn func(cols []string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	first := true
	for sc.Scan() {
		if first { // Kopfzeile
			first = false
			continue
		}
		if err := fn(strings.Split(sc.Text(), "\t")); err != nil {
			return err
		}
	}
	return sc.Err()
}

// ttNum: "tt0068646" -> 68646
func ttNum(s string) (uint32, bool) {
	if len(s) < 3 || s[:2] != "tt" {
		return 0, false
	}
	n, err := strconv.ParseUint(s[2:], 10, 32)
	return uint32(n), err == nil
}

func nullable(s string) any {
	if s == `\N` || s == "" {
		return nil
	}
	return s
}

func (l *Library) importIMDb(ctx context.Context) error {
	l.setStatus(func(s *Status) { s.IMDbRunning, s.IMDbErr = true, "" })
	err := l.doImportIMDb(ctx)
	l.setStatus(func(s *Status) {
		s.IMDbRunning = false
		if err != nil {
			s.IMDbErr = err.Error()
		} else {
			s.IMDbLast = time.Now()
		}
	})
	return err
}

func (l *Library) doImportIMDb(ctx context.Context) error {
	start := time.Now()
	// Ratings kompakt im Speicher: Stimmen<<7 | Rating*10 (≈ 1,6 Mio. Einträge, ~30 MB)
	ratings := make(map[uint32]uint32, 1<<21)
	err := l.fetchTSV(ctx, "title.ratings.tsv.gz", func(c []string) error {
		if len(c) < 3 {
			return nil
		}
		id, ok := ttNum(c[0])
		if !ok {
			return nil
		}
		r, _ := strconv.ParseFloat(c[1], 64)
		v, _ := strconv.ParseUint(c[2], 10, 32)
		if v > 1<<25-1 {
			v = 1<<25 - 1
		}
		ratings[id] = uint32(v)<<7 | uint32(r*10+0.5)
		return nil
	})
	if err != nil {
		return fmt.Errorf("Ratings: %w", err)
	}
	l.log.Info("IMDb-Ratings geladen", "anzahl", len(ratings))

	if _, err := l.db.Exec(ctx, "DROP TABLE IF EXISTS mw_titles_new"); err != nil {
		return err
	}
	if _, err := l.db.Exec(ctx, titlesDDL("mw_titles_new")); err != nil {
		return err
	}
	b := l.newBatch("INSERT IGNORE INTO mw_titles_new (tconst, type, title, original, norm, norm_orig, year, end_year, genres, rating, votes)")
	err = l.fetchTSV(ctx, "title.basics.tsv.gz", func(c []string) error {
		// tconst titleType primaryTitle originalTitle isAdult startYear endYear runtimeMinutes genres
		if len(c) < 9 || !keepTypes[c[1]] || c[4] == "1" {
			return nil
		}
		var rating, votes any
		if id, ok := ttNum(c[0]); ok {
			if p, ok := ratings[id]; ok {
				rating, votes = float64(p&0x7f)/10, int(p>>7)
			}
		}
		orig, normOrig := "", ""
		if c[3] != c[2] {
			orig, normOrig = c[3], release.Normalize(c[3])
		}
		genres := c[8]
		if genres == `\N` {
			genres = ""
		}
		return b.add(ctx, c[0], c[1], trunc(c[2], 512), trunc(orig, 512), trunc(release.Normalize(c[2]), 255),
			trunc(normOrig, 255), nullable(c[5]), nullable(c[6]), trunc(genres, 128), rating, votes)
	})
	if err == nil {
		err = b.flush(ctx)
	}
	if err != nil {
		_, _ = l.db.Exec(context.Background(), "DROP TABLE IF EXISTS mw_titles_new")
		return fmt.Errorf("Titel: %w", err)
	}
	if err := l.swap(ctx, "mw_titles"); err != nil {
		return err
	}
	// OMDb-Cache: was jetzt im Dataset steht oder alt ist, fliegt raus
	_, _ = l.db.Exec(ctx, "DELETE FROM mw_omdb WHERE fetched_at < ? OR tconst IN (SELECT tconst FROM mw_titles)", time.Now().AddDate(0, 0, -30))
	l.setStatus(func(s *Status) { s.IMDbTitles = b.total })
	l.log.Info("IMDb-Import fertig", "titel", b.total, "dauer", time.Since(start).Round(time.Second))
	return nil
}
