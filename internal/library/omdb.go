package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"media-watcher/internal/release"
)

// OMDb (https://www.omdbapi.com) wird nur gefragt, wenn ein Titel nicht im IMDb-Dataset
// steht – z. B. ganz neue Releases. Der kostenlose Key erlaubt 1.000 Abfragen pro Tag;
// Treffer landen in mw_omdb, Fehlversuche werden 24 h nicht wiederholt.

var omdbBase = "https://www.omdbapi.com/"

func url1(k, v string) string { return k + "=" + url.QueryEscape(v) }

type omdbTitle struct {
	Title
	seriesID string
}

type omdbResp struct {
	Response   string
	Error      string
	Title      string
	Year       string
	Genre      string
	Type       string
	ImdbID     string `json:"imdbID"`
	ImdbRating string `json:"imdbRating"`
	ImdbVotes  string `json:"imdbVotes"`
	SeriesID   string `json:"seriesID"`
}

func (l *Library) omdb(ctx context.Context, query string) *omdbTitle {
	if l.cfg.OMDbKey == "" {
		return nil
	}
	l.mu.Lock()
	if t, ok := l.omdbMiss[query]; ok && time.Since(t) < 24*time.Hour {
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()
	miss := func() *omdbTitle {
		l.mu.Lock()
		l.omdbMiss[query] = time.Now()
		l.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, omdbBase+"?apikey="+url.QueryEscape(l.cfg.OMDbKey)+"&"+query, nil)
	if err != nil {
		return nil
	}
	resp, err := l.http.Do(req)
	if err != nil {
		l.log.Debug("OMDb nicht erreichbar", "err", err)
		return nil // Netzwerkfehler: beim nächsten Mal wieder versuchen
	}
	defer resp.Body.Close()
	var o omdbResp
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&o) != nil || o.Response != "True" {
		if o.Error != "" {
			l.log.Debug("OMDb", "abfrage", query, "antwort", o.Error)
		}
		return miss()
	}
	t := &omdbTitle{seriesID: strings.ToLower(o.SeriesID)}
	t.TConst = strings.ToLower(o.ImdbID)
	t.Name = o.Title
	t.Type = map[string]string{"movie": "movie", "series": "tvSeries", "episode": "episode"}[o.Type]
	if len(o.Year) >= 4 {
		t.Year, _ = strconv.Atoi(o.Year[:4])
	}
	if o.Genre != "" && o.Genre != "N/A" {
		for _, g := range strings.Split(o.Genre, ",") {
			t.Genres = append(t.Genres, strings.TrimSpace(g))
		}
	}
	if r, err := strconv.ParseFloat(o.ImdbRating, 64); err == nil {
		t.Rating = r
		t.Votes, _ = strconv.Atoi(strings.ReplaceAll(o.ImdbVotes, ",", ""))
	}
	if t.TConst != "" && t.Type != "episode" {
		var rating, votes any
		if t.Votes > 0 {
			rating, votes = t.Rating, t.Votes
		}
		_, err := l.db.Exec(ctx, `INSERT INTO mw_omdb (tconst, type, title, original, norm, norm_orig, year, genres, rating, votes, fetched_at)
VALUES (?,?,?,'',?,'',?,?,?,?,?) ON DUPLICATE KEY UPDATE title=VALUES(title), genres=VALUES(genres), rating=VALUES(rating),
votes=VALUES(votes), fetched_at=VALUES(fetched_at)`,
			t.TConst, t.Type, trunc(t.Name, 512), trunc(release.Normalize(t.Name), 255), nullInt(t.Year),
			trunc(strings.Join(t.Genres, ","), 128), rating, votes, time.Now())
		if err != nil {
			l.log.Debug("OMDb-Cache nicht gespeichert", "err", err)
		}
	}
	return t
}
