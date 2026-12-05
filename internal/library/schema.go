package library

import (
	"context"
	"strings"

	"media-watcher/internal/mariadb"
)

// Tabellen in MariaDB. Alle mit Präfix mw_, damit sie in einer gemeinsamen Datenbank
// nicht stören.
//
//	mw_titles    IMDb-Dataset (Filme und Serien, Genres, Rating) – täglich ersetzt
//	mw_omdb      Nachschlage-Cache für Titel, die (noch) nicht im Dataset stehen
//	mw_library   Plex-Bestand (Filme und Episoden) – täglich ersetzt
//	mw_releases  jedes geprüfte Release mit Entscheidung und Grund
//	mw_follows   verfolgte Serien
//	mw_meta      Zeitpunkte der letzten Abgleiche
func titlesDDL(name string) string {
	return `CREATE TABLE IF NOT EXISTS ` + name + ` (
  tconst VARCHAR(12) NOT NULL PRIMARY KEY,
  type VARCHAR(16) NOT NULL,
  title VARCHAR(512) NOT NULL,
  original VARCHAR(512) NOT NULL DEFAULT '',
  norm VARCHAR(255) NOT NULL,
  norm_orig VARCHAR(255) NOT NULL DEFAULT '',
  year SMALLINT NULL,
  end_year SMALLINT NULL,
  genres VARCHAR(128) NOT NULL DEFAULT '',
  rating DECIMAL(3,1) NULL,
  votes INT NULL,
  KEY k_norm (norm),
  KEY k_norm_orig (norm_orig)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`
}

func libraryDDL(name string) string {
	return `CREATE TABLE IF NOT EXISTS ` + name + ` (
  id INT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  kind VARCHAR(8) NOT NULL,
  tconst VARCHAR(12) NULL,
  title VARCHAR(512) NOT NULL,
  norm VARCHAR(255) NOT NULL,
  norm_orig VARCHAR(255) NOT NULL DEFAULT '',
  year SMALLINT NULL,
  season SMALLINT NOT NULL DEFAULT 0,
  episode SMALLINT NOT NULL DEFAULT 0,
  source VARCHAR(8) NOT NULL DEFAULT '',
  uhd TINYINT(1) NOT NULL DEFAULT 0,
  plex_key VARCHAR(32) NOT NULL,
  section VARCHAR(128) NOT NULL DEFAULT '',
  path VARCHAR(1024) NOT NULL DEFAULT '',
  KEY k_tconst (tconst),
  KEY k_norm (norm),
  KEY k_norm_orig (norm_orig)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`
}

var schema = []string{
	titlesDDL("mw_titles"),
	strings.Replace(titlesDDL("mw_omdb"), "  KEY k_norm (norm),", "  fetched_at DATETIME NOT NULL,\n  KEY k_norm (norm),", 1),
	libraryDDL("mw_library"),
	`CREATE TABLE IF NOT EXISTS mw_releases (
  name VARCHAR(255) NOT NULL PRIMARY KEY,
  section VARCHAR(128) NOT NULL DEFAULT '',
  kind VARCHAR(8) NOT NULL,
  tconst VARCHAR(12) NULL,
  imdb_title VARCHAR(512) NOT NULL DEFAULT '',
  norm VARCHAR(255) NOT NULL,
  year SMALLINT NULL,
  season SMALLINT NOT NULL DEFAULT 0,
  episode SMALLINT NOT NULL DEFAULT 0,
  source VARCHAR(8) NOT NULL DEFAULT '',
  uhd TINYINT(1) NOT NULL DEFAULT 0,
  repack TINYINT(1) NOT NULL DEFAULT 0,
  rating DECIMAL(3,1) NULL,
  votes INT NULL,
  genres VARCHAR(128) NOT NULL DEFAULT '',
  decision VARCHAR(8) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  status VARCHAR(8) NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  KEY k_tconst (tconst),
  KEY k_norm (norm),
  KEY k_updated (updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
	`CREATE TABLE IF NOT EXISTS mw_follows (
  norm VARCHAR(255) NOT NULL PRIMARY KEY,
  tconst VARCHAR(12) NULL,
  title VARCHAR(512) NOT NULL,
  since DATETIME NOT NULL,
  KEY k_tconst (tconst)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
	`CREATE TABLE IF NOT EXISTS mw_meta (
  k VARCHAR(64) NOT NULL PRIMARY KEY,
  v VARCHAR(255) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
}

func (l *Library) migrate(ctx context.Context) error {
	for _, q := range schema {
		if _, err := l.db.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (l *Library) meta(ctx context.Context, k string) string {
	r, err := l.db.Query(ctx, "SELECT v FROM mw_meta WHERE k = ?", k)
	if err != nil || len(r.Rows) == 0 {
		return ""
	}
	return r.Rows[0].Str(0)
}

func (l *Library) setMeta(ctx context.Context, k, v string) {
	_, _ = l.db.Exec(ctx, "INSERT INTO mw_meta (k, v) VALUES (?, ?) ON DUPLICATE KEY UPDATE v = VALUES(v)", k, v)
}

// swap ersetzt eine Tabelle atomar durch ihre frisch befüllte _new-Version.
func (l *Library) swap(ctx context.Context, table string) error {
	if _, err := l.db.Exec(ctx, "DROP TABLE IF EXISTS "+table+"_old"); err != nil {
		return err
	}
	if _, err := l.db.Exec(ctx, "RENAME TABLE "+table+" TO "+table+"_old, "+table+"_new TO "+table); err != nil {
		return err
	}
	_, err := l.db.Exec(ctx, "DROP TABLE IF EXISTS "+table+"_old")
	return err
}

// batch sammelt Zeilen für INSERT … VALUES (…),(…) und schickt sie in Blöcken.
type batch struct {
	l      *Library
	prefix string
	b      strings.Builder
	n      int
	total  int
}

func (l *Library) newBatch(prefix string) *batch { return &batch{l: l, prefix: prefix} }

func (b *batch) add(ctx context.Context, args ...any) error {
	row, err := mariadb.Interpolate("("+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+")", args...)
	if err != nil {
		return err
	}
	if b.n > 0 {
		b.b.WriteByte(',')
	}
	b.b.WriteString(row)
	b.n++
	b.total++
	if b.b.Len() > 1<<20 {
		return b.flush(ctx)
	}
	return nil
}

func (b *batch) flush(ctx context.Context) error {
	if b.n == 0 {
		return nil
	}
	_, err := b.l.db.Exec(ctx, b.prefix+" VALUES "+b.b.String())
	b.b.Reset()
	b.n = 0
	return err
}
