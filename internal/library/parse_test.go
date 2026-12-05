package library

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"media-watcher/internal/release"
)

func TestReadTSV(t *testing.T) {
	in := "tconst\ttitleType\tprimaryTitle\n" +
		"tt0068646\tmovie\tThe Godfather\n" +
		"tt0903747\ttvSeries\tBreaking Bad\n"
	var got []string
	if err := readTSV(strings.NewReader(in), func(c []string) error { got = append(got, c[0]+"|"+c[2]); return nil }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "tt0068646|The Godfather,tt0903747|Breaking Bad" {
		t.Fatal(got)
	}
	if n, ok := ttNum("tt0068646"); !ok || n != 68646 {
		t.Fatal(n, ok)
	}
	if _, ok := ttNum("nm0000001"); ok {
		t.Fatal("nm akzeptiert")
	}
}

func TestSourceOf(t *testing.T) {
	for file, want := range map[string]string{
		"/data/Movies/Der Pate (1972)/Der Pate (1972).mkv":                                  "",
		"/data/Movies/Der.Pate.1972.German.DL.1080p.BluRay.x264-GRP/der.pate.1080p-grp.mkv": release.BluRay,
		"/data/Movies/X (2023)/X.2023.German.1080p.WEB.h264-ABC.mkv":                        release.WEB,
	} {
		if got := sourceOf(file); got != want {
			t.Errorf("%s: %q, erwartet %q", file, got, want)
		}
	}
}

func TestPlexPaging(t *testing.T) {
	const total = 2500
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
		size, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Size"))
		var c plexContainer
		c.MediaContainer.TotalSize = total
		for i := start; i < start+size && i < total; i++ {
			c.MediaContainer.Metadata = append(c.MediaContainer.Metadata, plexMeta{RatingKey: strconv.Itoa(i),
				Guid: []plexGuid{{ID: "tmdb://1"}, {ID: "imdb://tt00" + strconv.Itoa(i)}}})
		}
		json.NewEncoder(w).Encode(c)
	}))
	defer srv.Close()
	l := New(Config{PlexURL: srv.URL, PlexToken: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	items, err := l.plexAll(context.Background(), "/library/sections/1/all", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != total || items[total-1].RatingKey != strconv.Itoa(total-1) || imdbGuid(items[5].Guid) != "tt005" {
		t.Fatalf("%d Einträge", len(items))
	}
	l.cfg.PlexToken = "falsch"
	if _, err := l.plexAll(context.Background(), "/x", nil); err == nil || !strings.Contains(err.Error(), "Token") {
		t.Fatalf("401 nicht erkannt: %v", err)
	}
}

func TestOMDbParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("i") {
		case "tt1":
			io.WriteString(w, `{"Response":"True","Title":"Neu","Year":"2026","Genre":"Action, Sci-Fi","Type":"movie","imdbID":"tt1","imdbRating":"7.1","imdbVotes":"1,234"}`)
		default:
			io.WriteString(w, `{"Response":"False","Error":"Incorrect IMDb ID."}`)
		}
	}))
	defer srv.Close()
	old := omdbBase
	omdbBase = srv.URL + "/"
	defer func() { omdbBase = old }()
	// ohne Datenbank: Cache-Schreiben schlägt still fehl, das Ergebnis zählt
	l := New(Config{OMDbKey: "k"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := l.omdb(context.Background(), url1("i", "tt1"))
	if got == nil || got.Name != "Neu" || got.Year != 2026 || got.Rating != 7.1 || got.Votes != 1234 ||
		strings.Join(got.Genres, "|") != "Action|Sci-Fi" {
		t.Fatalf("%+v", got)
	}
	if l.omdb(context.Background(), url1("i", "tt2")) != nil {
		t.Fatal("Fehlantwort als Treffer")
	}
}

func TestPlexGuidBeideFelder(t *testing.T) {
	raw := `{"MediaContainer":{"size":1,"Metadata":[{"ratingKey":"7","title":"Der Pate","year":1972,
"guid":"plex://movie/5d776826","Guid":[{"id":"imdb://tt0068646"},{"id":"tmdb://238"}],
"Media":[{"id":3,"videoResolution":"1080","Part":[{"file":"/data/Movies/Der Pate (1972)/Der Pate (1972).mkv"}]}]}]}}`
	var c plexContainer
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	m := c.MediaContainer.Metadata[0]
	if imdbGuid(m.Guid) != "tt0068646" || m.PlexGUID != "plex://movie/5d776826" {
		t.Fatalf("%+v", m)
	}
}
