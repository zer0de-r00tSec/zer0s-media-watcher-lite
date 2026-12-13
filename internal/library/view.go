package library

import (
	"context"
	"time"

	"media-watcher/internal/release"
)

// Decision: eine gespeicherte Entscheidung (für die Oberfläche).
type Decision struct {
	When     time.Time
	Name     string
	Section  string
	TConst   string
	Action   string
	Reason   string
	Status   string
	Rating   float64
	Votes    int
	Genres   string
	IMDbName string
	Season   int // 0 = keine Serie
	Episode  int // 0 = Staffel-Pack
	Norm     string
	Series   bool
}

// Recent liefert die letzten Entscheidungen. filter: "" (alle), "load" oder "skip".
// offset: so viele neueste überspringen (Seiten in der Oberfläche).
func (l *Library) Recent(ctx context.Context, filter, q string, limit, offset int) ([]Decision, error) {
	where, args := "1=1", []any{}
	switch filter {
	case "load":
		where += " AND decision <> 'skip'"
	case "skip":
		where += " AND decision = 'skip'"
	}
	if q != "" {
		where += " AND (name LIKE ? OR imdb_title LIKE ? OR tconst = ?)"
		like := "%" + escapeLike(q) + "%"
		args = append(args, like, like, q)
	}
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	r, err := l.db.Query(ctx, `SELECT updated_at, name, section, COALESCE(tconst,''), decision, reason, status,
  COALESCE(rating,0), COALESCE(votes,0), genres, imdb_title, season, episode, norm, kind FROM mw_releases WHERE `+where+` ORDER BY updated_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	var out []Decision
	for _, row := range r.Rows {
		t, _ := time.ParseInLocation("2006-01-02 15:04:05", row.Str(0), time.Local)
		out = append(out, Decision{When: t, Name: row.Str(1), Section: row.Str(2), TConst: row.Str(3), Action: row.Str(4),
			Reason: row.Str(5), Status: row.Str(6), Rating: row.Float(7), Votes: int(row.Int(8)), Genres: row.Str(9), IMDbName: row.Str(10),
			Season: int(row.Int(11)), Episode: int(row.Int(12)), Norm: row.Str(13), Series: row.Str(14) == "series"})
	}
	return out, nil
}

func escapeLike(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' || s[i] == '_' || s[i] == '\\' {
			out = append(out, '\\')
		}
		out = append(out, s[i])
	}
	return string(out)
}

type Follow struct {
	Norm   string
	TConst string
	Title  string
	Since  time.Time
}

func (l *Library) Follows(ctx context.Context) ([]Follow, error) {
	r, err := l.db.Query(ctx, "SELECT norm, COALESCE(tconst,''), title, since FROM mw_follows ORDER BY title")
	if err != nil {
		return nil, err
	}
	var out []Follow
	for _, row := range r.Rows {
		t, _ := time.ParseInLocation("2006-01-02 15:04:05", row.Str(3), time.Local)
		out = append(out, Follow{Norm: row.Str(0), TConst: row.Str(1), Title: row.Str(2), Since: t})
	}
	return out, nil
}

// Decision liefert die gespeicherte Entscheidung zu einem Release.
func (l *Library) Decision(ctx context.Context, name string) (Decision, bool, error) {
	r, err := l.db.Query(ctx, `SELECT updated_at, name, section, COALESCE(tconst,''), decision, reason, status,
  COALESCE(rating,0), COALESCE(votes,0), genres, imdb_title, season, episode, norm, kind FROM mw_releases WHERE name = ?`, name)
	if err != nil || len(r.Rows) == 0 {
		return Decision{}, false, err
	}
	row := r.Rows[0]
	t, _ := time.ParseInLocation("2006-01-02 15:04:05", row.Str(0), time.Local)
	return Decision{When: t, Name: row.Str(1), Section: row.Str(2), TConst: row.Str(3), Action: row.Str(4),
		Reason: row.Str(5), Status: row.Str(6), Rating: row.Float(7), Votes: int(row.Int(8)), Genres: row.Str(9),
		IMDbName: row.Str(10), Season: int(row.Int(11)), Episode: int(row.Int(12)), Norm: row.Str(13),
		Series: row.Str(14) == "series"}, true, nil
}

// ClearSkipped löscht übersprungene Einträge aus der Liste. Geladene bleiben: sie sind das
// Gedächtnis für die Dupe-Regeln.
func (l *Library) ClearSkipped(ctx context.Context) (int64, error) {
	res, err := l.db.Exec(ctx, "DELETE FROM mw_releases WHERE decision = 'skip' AND status = 'skipped'")
	if err != nil {
		return 0, err
	}
	return res.AffectedRows, nil
}

// HaveEpisode: Folge (oder ein Staffel-Pack, der sie enthält) ist schon in Plex oder geladen.
func (l *Library) HaveEpisode(ctx context.Context, name, section string) (bool, error) {
	rel := ApplyKind(release.Parse(name), l.rulesFor(section).Kind)
	if !rel.Series || rel.Season == 0 {
		return false, nil
	}
	have, _, err := l.holdings(ctx, rel, "", name)
	return len(have) > 0, err
}
