package main

import (
	"context"
	"log/slog"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/library"
	"media-watcher/internal/mariadb"
)

func newLibrary(cfg *config.Config, log *slog.Logger) *library.Library {
	l := cfg.Library
	return library.New(library.Config{
		DB: mariadb.Config{Host: l.DB.Host, Port: l.DB.Port, User: l.DB.User, Password: l.DB.Password,
			Database: l.DB.Name, Timeout: 60 * time.Second},
		IMDbHour: l.IMDbHour, OMDbKey: l.OMDbKey,
		PlexURL: l.PlexURL, PlexToken: l.PlexToken, PlexHour: l.PlexHour,
		Rules:    toRules(l.GlobalRules(), l.UnknownSource),
		Sections: sectionRules(cfg),
	}, log)
}

func toRules(r config.SectionRules, unknown string) library.Rules {
	return library.Rules{MinRating: r.MinRating, MinVotes: r.MinVotes, Unrated: r.Unrated,
		ExcludeGenres: r.ExcludeGenres, AllowGenres: r.AllowGenres, SeriesAllowOnly: r.SeriesAllowOnly,
		SeriesFromS01: r.SeriesFromS01, UnknownSource: unknown}
}

// sectionRules: aufgelöste Regeln für jede bekannte Section.
func sectionRules(cfg *config.Config) map[string]library.SectionRules {
	out := map[string]library.SectionRules{}
	for _, name := range cfg.SectionNames() {
		r := cfg.Library.RulesFor(name)
		out[name] = library.SectionRules{Off: r.Mode == config.RulesOff, Kind: cfg.SectionKind(name),
			Rules: toRules(r, cfg.Library.UnknownSource)}
	}
	return out
}

// gate verbindet den Download mit dem Bestand.
type gate struct{ l *library.Library }

func (g gate) Check(ctx context.Context, name, section, nfo string, record bool) (bool, bool, string) {
	v, _ := g.l.Check(ctx, name, section, nfo, record)
	return v.Load(), v.Overwrite(), v.Reason
}

func (g gate) Finished(name string, ok bool) { g.l.Finished(name, ok) }
