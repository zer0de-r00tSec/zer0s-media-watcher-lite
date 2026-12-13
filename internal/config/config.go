// Package config lädt und validiert die JSON-Konfiguration.
// Secrets (Telegram-Token, Web-Passwort) kommen bevorzugt aus Umgebungsvariablen.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Encode-Modi
const (
	EncodeNever = "never"
	EncodeX265  = "x265"
	EncodeNVENC = "nvenc"
)

// aktuelle Konfigurationsversion (für Migrationen alter Dateien)
const currentVersion = 3

type Config struct {
	Version int `json:"config_version"`

	// Wurzel der Downloads; darunter liegen die Section-Ordner (Filme, Serien, ...).
	WatchRoot string `json:"watch_root"`
	// Nur ohne Modul „Verarbeitung“: fertige Downloads (SFV 100 %) hierhin verschieben,
	// <done_root>/<Section>/<Release>. Leer = sie bleiben unter watch_root liegen.
	DoneRoot string `json:"done_root"`
	// Modul „Verarbeitung“ (Entpacken, Untertitel, Encode, FileBot, Transfer)
	Process Process `json:"process"`
	// Arbeitsordner für Filebot-Ausgabe. Sollte auf DEMSELBEN Docker-Volume wie
	// watch_root liegen, damit Filebot per Rename statt Kopie arbeitet.
	WorkDir string `json:"work_dir"`
	// Status-Datei (überlebt Neustarts).
	StateFile string `json:"state_file"`

	CompleteMarker  string `json:"complete_marker"`
	ScanIntervalSec int    `json:"scan_interval_sec"`
	SettleSec       int    `json:"settle_sec"`
	DryRun          bool   `json:"dry_run"`
	// Debug: Reiter „Announces“ mit Rohzeilen in der Übersicht (beeinflusst das Log-Level nicht mehr)
	Debug bool `json:"debug"`
	// LogLevel: debug | info | warn | error (Env MW_LOG_LEVEL). LogTage: Log-Datei und Log-Seite
	// behalten nur so viele Tage (0 = unbegrenzt).
	LogLevel      string `json:"log_level"`
	LogTage       int    `json:"log_tage"`
	Workers       int    `json:"workers"`
	EncodeWorkers int    `json:"encode_workers"`
	// Priorität der Encodes (nice 0–19). 10 = Plex & Co. haben immer Vorrang.
	EncodeNice     int      `json:"encode_nice"`
	Umask          string   `json:"umask"`
	IgnoreKeywords []string `json:"ignore_keywords"`

	// Section-Ordner -> Standard-Profil
	Sections map[string]string  `json:"sections"`
	Profiles map[string]Profile `json:"profiles"`
	Classify Classify           `json:"classify"`

	Subs     Subs     `json:"subs"`
	Cleanup  Cleanup  `json:"cleanup"`
	Tools    Tools    `json:"tools"`
	Filebot  Filebot  `json:"filebot"`
	Transfer Transfer `json:"transfer"`
	Telegram Telegram `json:"telegram"`
	Web      Web      `json:"web"`
	FTP      FTP      `json:"ftp"`
	IRC      IRC      `json:"irc"`
	// Bestand: IMDb-Rating/Genre, Plex-Abgleich, Dupe-Regeln (MariaDB)
	Library Library `json:"library"`

	// Hinweise aus der Validierung (nicht gespeichert), werden in der Oberfläche angezeigt
	Warnings []string `json:"-"`
}

// FTP: Download direkt von der Site (ersetzt FTPRush).
type FTP struct {
	Enabled            bool   `json:"enabled"`
	Host               string `json:"host"`
	Port               int    `json:"port"`
	User               string `json:"user"`
	Password           string `json:"password"`
	TLS                string `json:"tls"` // explicit | none
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	ProtectData        bool   `json:"protect_data"`
	PassiveUseHost     bool   `json:"passive_use_host"`
	TimeoutSec         int    `json:"timeout_sec"`

	PollIntervalSec int `json:"poll_interval_sec"`
	// parallele Datenverbindungen pro Release (Site-Login-Limit beachten: +1 für das Polling)
	Connections int `json:"connections"`
	// false: beim ersten Start vorhandene Releases NICHT herunterladen, nur neue
	Backfill bool `json:"backfill"`
	// Ordner im Release, an dem das Zipscript "komplett" signalisiert
	CompleteRegex string `json:"complete_regex"`
	// Unterordner, die nicht geladen werden
	SkipDirs []string `json:"skip_dirs"`
	// zusätzlich zum IRC die Site regelmäßig abfragen (ohne IRC immer an)
	Poll bool `json:"poll"`
	// Versuche, bis die SFV stimmt; danach wird der Ordner gelöscht
	MaxAttempts   int `json:"max_attempts"`
	RetryDelaySec int `json:"retry_delay_sec"`
	// Fallback beim erneuten Laden: <archive_root>/<SECTION>/<release>
	ArchiveRoot string `json:"archive_root"`
	// Dateien, die nicht geladen werden (Glob-Muster, ohne Groß/Klein). Dotfiles
	// (.message, .imdb, .debug …) werden immer übersprungen.
	SkipFiles []string `json:"skip_files"`
	// [NUKED]-…, (incomplete)-… u.ä. überspringen (Ordnernamen, die mit [ oder ( beginnen)
	SkipNuked bool `json:"skip_nuked"`
	// optionale Excludes für alle Sections (Standard: keine – es zählen die Allow-Filter)
	Exclude []string `json:"exclude"`
	// Mindestens so viel muss nach dem Download noch frei sein (GB). Gerechnet wird
	// mit doppelter Release-Größe (Archive + entpackt).
	MinFreeGB int    `json:"min_free_gb"`
	StateFile string `json:"state_file"`

	Sections []FTPSection `json:"sections"`
}

// IRC: Announce-Channel als Auslöser. Bei [KOMPLETT] wird sofort geladen.
type IRC struct {
	Enabled  bool   `json:"enabled"`
	Server   string `json:"server"`
	Port     int    `json:"port"`
	TLS      bool   `json:"tls"`
	Insecure bool   `json:"insecure"`
	Nick     string `json:"nick"`
	// Channels: "#chan" oder "#chan key", einer pro Eintrag
	Channels []string `json:"channels"`
	// Nicks der Announce-Bots (leer = alle)
	Bots []string `json:"bots"`
	// per FTP "SITE INVITE <nick>" vor dem Join
	SiteInvite bool `json:"site_invite"`
	// rohe IRC-Befehle nach dem Login, z.B. "PRIVMSG bot :!invite"
	ConnectCommands []string `json:"connect_commands"`
	NewRegex        string   `json:"new_regex"`
	CompleteRegex   string   `json:"complete_regex"`
	// nur Env: MW_IRC_PASS (Server-Passwort), MW_IRC_NICKSERV_PASS
	ServerPass   string `json:"server_pass,omitempty"`
	NickServPass string `json:"nickserv_pass,omitempty"`
	// nur Env: MW_IRC_FISH_KEY (FiSH/Blowfish, "cbc:" davor für CBC)
	FishKey string `json:"fish_key,omitempty"`
}

// Process: Modul „Verarbeitung“. Aus = reiner Downloader.
type Process struct {
	Enabled bool `json:"enabled"`
}

type FTPSection struct {
	Enabled *bool    `json:"enabled"` // nil = an
	Remote  string   `json:"remote"`  // Pfad auf der Site, z.B. /MOVIES-DE
	Local   string   `json:"local"`   // lokaler Section-Ordner, z.B. Filme
	Filters []string `json:"filters"` // FTPRush-Syntax oder Go-Regex; einer muss passen
	Exclude []string `json:"exclude"`
}

// Active: Section wird gepollt.
func (s FTPSection) Active() bool { return s.Enabled == nil || *s.Enabled }

func boolPtr(b bool) *bool { return &b }

type Profile struct {
	// TheMovieDB oder TheTVDB
	DB string `json:"db"`
	// Zielordner (im Container), z.B. /dest/NAS_Filme/Movies
	Dest   string `json:"dest"`
	Encode Encode `json:"encode"`
}

type Encode struct {
	Mode string `json:"mode"` // never | x265 | nvenc
	// Codecs, die nie neu encodiert werden (bereits effizient).
	SkipCodecs []string `json:"skip_codecs"`
	// HDR/Dolby-Vision-Quellen nie anfassen (Metadaten gingen sonst verloren).
	SkipHDR bool `json:"skip_hdr"`
	// Ergebnis verwerfen, wenn es nicht kleiner ist als das Original.
	KeepIfLarger bool `json:"keep_if_larger"`

	// x265-Threadpool pro Encode (0 = alle Kerne). Bei 2 parallelen Encodes auf
	// einer CPU mit 16 Threads bleiben mit 6 noch 4 Threads frei.
	Threads int `json:"threads"`

	CRF    int    `json:"crf"`
	Preset string `json:"preset"`
	TenBit bool   `json:"ten_bit"`
	Tune   string `json:"tune"`

	NvencCQ     int    `json:"nvenc_cq"`
	NvencPreset string `json:"nvenc_preset"`

	ExtraArgs []string `json:"extra_args"`
}

type Classify struct {
	// Erkennung aus dem Release-Namen aktiv?
	Enabled bool `json:"enabled"`
	// true: Erkennung entscheidet das Profil. false: Section-Ordner entscheidet,
	// die Erkennung wird nur geloggt.
	Override bool `json:"override"`
	// erkannte Art -> Profil (movie, movie4k, series, docu_movie, docu_series)
	KindProfiles map[string]string `json:"kind_profiles"`
}

// Subs: nur Forced-Untertitel in diesen Sprachen kommen in den Hauptordner.
type Subs struct {
	ForcedOnly bool     `json:"forced_only"`
	Langs      []string `json:"langs"`
	// "film-forced.idx" ohne Sprachkürzel = deutsch (in German-Releases üblich)
	UntaggedIsDE bool `json:"untagged_is_de"`
}

type Cleanup struct {
	Extensions []string `json:"extensions"`
	Dirs       []string `json:"dirs"`
}

type Tools struct {
	Extractor string `json:"extractor"` // auto | Pfad zu unrar oder unar
	Filebot   string `json:"filebot"`
	FFmpeg    string `json:"ffmpeg"`
	FFprobe   string `json:"ffprobe"`
}

type Filebot struct {
	Lang      string   `json:"lang"`
	Format    string   `json:"format"`
	NonStrict bool     `json:"non_strict"`
	ExtraArgs []string `json:"extra_args"`
}

type Transfer struct {
	// skip: vorhandene Zieldatei behalten (Job schlägt fehl). overwrite: ersetzen.
	Conflict string `json:"conflict"`
}

type Telegram struct {
	Enabled       bool   `json:"enabled"`
	Token         string `json:"token"`
	ChatID        string `json:"chat_id"`
	NotifySuccess bool   `json:"notify_success"`
}

// Library: Bestand in MariaDB. Vor jedem Download wird geprüft: IMDb-Rating/Genre,
// Serien erst ab S01, Dupes (BluRay schlägt WEB, REPACK ersetzt, 4K ist extra).
// Secrets nur per Env: MW_DB_PASS, MW_PLEX_TOKEN, MW_OMDB_KEY.
type Library struct {
	Enabled bool      `json:"enabled"`
	DB      LibraryDB `json:"db"`
	// Stunde (0–23) für den täglichen IMDb-Import, -1 = aus
	IMDbHour int `json:"imdb_hour"`
	// OMDb-Key (nur Env): Rückfall für ganz neue Titel, 1.000 Abfragen/Tag frei
	OMDbKey string `json:"omdb_key,omitempty"`
	// Plex: z. B. http://192.168.1.10:32400, Token nur per Env
	PlexURL   string `json:"plex_url"`
	PlexToken string `json:"plex_token,omitempty"`
	PlexHour  int    `json:"plex_hour"`

	// Regeln (0 = aus)
	MinRating float64 `json:"min_rating"`
	MinVotes  int     `json:"min_votes"`
	// Titel ohne IMDb-Daten oder mit weniger als min_votes Stimmen: grab | skip
	Unrated       string   `json:"unrated"`
	ExcludeGenres []string `json:"exclude_genres"`
	// Erlaubt-Liste: nur Titel mit mindestens einem dieser IMDb-Genres (leer = alle)
	AllowGenres []string `json:"allow_genres"`
	// nur Serien von der Serien-Liste laden (Reiter „Bestand“), dafür alle Staffeln
	SeriesAllowOnly bool `json:"series_allow_only"`
	// neue Serien nur, wenn sie mit S01E01 bzw. dem S01-Pack beginnen
	SeriesFromS01 bool `json:"series_from_s01"`
	// Plex-Dateien ohne erkennbare Quelle (FileBot benennt um) gelten als: bluray | web
	UnknownSource string `json:"unknown_source"`

	// Regeln je Section. Schlüssel = lokaler Section-Ordner (ftp.sections[].local).
	// Sections ohne Eintrag nutzen die globalen Regeln oben.
	Sections map[string]SectionRules `json:"sections,omitempty"`
}

// Modi der Section-Regeln
const (
	RulesGlobal = "global" // globale Regeln
	RulesOwn    = "own"    // eigene Regeln (die Felder unten)
	RulesOff    = "off"    // ohne Bestand-Prüfung laden (wird trotzdem als Bestand gemerkt)
)

// Arten einer Section für den Bestand
const (
	KindAuto    = "auto"    // aus dem Release-Namen (bzw. dem Profil der Section)
	KindMovie   = "movie"   // immer Film
	KindMovie4K = "movie4k" // immer Film, 4K-Sammlung
	KindSeries  = "series"  // immer Serie
	KindDocu    = "docu"    // Doku: Film oder Serie wie im Namen
)

// SectionKinds in der Reihenfolge der Auswahl.
var SectionKinds = []string{KindAuto, KindMovie, KindMovie4K, KindSeries, KindDocu}

// SectionRules: eigene Bestand-Regeln einer Section.
type SectionRules struct {
	Mode string `json:"mode"` // global | own | off
	Kind string `json:"kind"` // auto | movie | movie4k | series | docu

	// nur bei mode = own
	MinRating       float64  `json:"min_rating"`
	MinVotes        int      `json:"min_votes"`
	Unrated         string   `json:"unrated"`
	ExcludeGenres   []string `json:"exclude_genres"`
	AllowGenres     []string `json:"allow_genres"`
	SeriesAllowOnly bool     `json:"series_allow_only"`
	SeriesFromS01   bool     `json:"series_from_s01"`
}

// GlobalRules liefert die globalen Regeln als Section-Regeln (Vorlage für „eigene“).
func (l Library) GlobalRules() SectionRules {
	return SectionRules{Mode: RulesGlobal, Kind: KindAuto, MinRating: l.MinRating, MinVotes: l.MinVotes,
		Unrated: l.Unrated, ExcludeGenres: append([]string(nil), l.ExcludeGenres...),
		AllowGenres: append([]string(nil), l.AllowGenres...), SeriesAllowOnly: l.SeriesAllowOnly,
		SeriesFromS01: l.SeriesFromS01}
}

// RulesFor liefert die Regeln einer Section: eigene, sonst die globalen (Mode/Kind bleiben erhalten).
func (l Library) RulesFor(section string) SectionRules {
	sr, ok := l.Sections[section]
	g := l.GlobalRules()
	if !ok {
		return g
	}
	if sr.Kind == "" {
		sr.Kind = KindAuto
	}
	if sr.Mode != RulesOwn {
		g.Mode, g.Kind = sr.Mode, sr.Kind
		if g.Mode == "" {
			g.Mode = RulesGlobal
		}
		return g
	}
	if sr.Unrated == "" {
		sr.Unrated = l.Unrated
	}
	return sr
}

// SectionKind: Art einer Section; „auto“ wird – falls möglich – aus dem Profil der
// Section abgeleitet (Profil movie4k = 4K-Sammlung).
func (c *Config) SectionKind(section string) string {
	k := c.Library.RulesFor(section).Kind
	if k != KindAuto {
		return k
	}
	if c.Process.Enabled && c.Sections[section] == "movie4k" {
		return KindMovie4K
	}
	return KindAuto
}

// SectionNames: alle bekannten Sections (lokale Ordner), sortiert.
func (c *Config) SectionNames() []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range c.FTP.Sections {
		add(s.Local)
	}
	if c.Process.Enabled {
		for s := range c.Sections {
			add(s)
		}
	}
	for s := range c.Library.Sections {
		add(s)
	}
	sort.Strings(out)
	return out
}

type LibraryDB struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	Name     string `json:"name"`
}

type Web struct {
	Listen string `json:"listen"`
	// Login: Anmeldeseite für die Oberfläche (Standard aus – läuft nur lokal).
	// Greift nur mit Passwort (MW_WEB_PASSWORD). Override: MW_WEB_LOGIN.
	Login    bool   `json:"login"`
	User     string `json:"user"`
	Password string `json:"password"`
}

const movieFilter = `/(?i)(?=.*german)(?=.*202[0-9])(?=.*[._-](bluray|web)[._-])/`

// LogLevels in der Reihenfolge der Auswahl.
var LogLevels = []string{"debug", "info", "warn", "error"}

// NormLogLevel liefert ein gültiges Level (unbekannt/leer -> info).
func NormLogLevel(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "warning" {
		v = "warn"
	}
	for _, l := range LogLevels {
		if v == l {
			return v
		}
	}
	return "info"
}

func Default() *Config {
	x265 := Encode{
		Mode: EncodeNever, SkipCodecs: []string{"hevc", "av1"}, SkipHDR: true, KeepIfLarger: true,
		CRF: 18, Preset: "slow", TenBit: true, Threads: 6, NvencCQ: 19, NvencPreset: "p7",
	}
	enc := x265
	enc.Mode = EncodeX265
	anime := enc
	anime.Tune = "animation"
	return &Config{
		Version:         currentVersion,
		Process:         Process{Enabled: true},
		WatchRoot:       "/media/incoming",
		WorkDir:         "/media/.media-watcher",
		StateFile:       "/config/state.json",
		CompleteMarker:  "[VOLLSTÄNDIG",
		ScanIntervalSec: 10,
		LogLevel:        "info",
		LogTage:         3,
		SettleSec:       15,
		Workers:         3,
		EncodeWorkers:   2,
		EncodeNice:      10,
		Umask:           "0000",
		IgnoreKeywords:  []string{"proof", "sample"},
		Sections: map[string]string{
			"Filme": "movie", "Filme-4K": "movie4k", "Serien": "series", "Dokus": "docu_series",
		},
		Profiles: map[string]Profile{
			"movie":        {DB: "TheMovieDB", Dest: "/dest/NAS_Filme/Movies", Encode: enc},
			"movie4k":      {DB: "TheMovieDB", Dest: "/dest/NAS_Filme-4K/Movies", Encode: x265},
			"series":       {DB: "TheTVDB", Dest: "/dest/NAS_Serien/TV Shows", Encode: enc},
			"docu_movie":   {DB: "TheMovieDB", Dest: "/dest/NAS_Filme/Movies", Encode: enc},
			"docu_series":  {DB: "TheTVDB", Dest: "/dest/NAS_Dokus/TV Shows", Encode: enc},
			"anime_movie":  {DB: "TheMovieDB", Dest: "/dest/NAS_Filme/Movies", Encode: anime},
			"anime_series": {DB: "TheTVDB", Dest: "/dest/NAS_Serien/TV Shows", Encode: anime},
		},
		Classify: Classify{
			Enabled: true, Override: true,
			KindProfiles: map[string]string{
				"movie": "movie", "movie4k": "movie4k", "series": "series",
				"docu_movie": "docu_movie", "docu_series": "docu_series",
				"anime_movie": "anime_movie", "anime_series": "anime_series",
			},
		},
		Subs: Subs{ForcedOnly: true, UntaggedIsDE: true, Langs: []string{"de", "ger", "german", "deu", "deutsch"}},
		Cleanup: Cleanup{
			Extensions: []string{".rar", ".sfv", ".nfo", ".nzb", ".jpg", ".jpeg", ".png", ".diz", ".chk", ".log", ".url", ".txt", ".exe"},
			Dirs:       []string{"proof", "sample", "covers", "subs"},
		},
		Tools:    Tools{Extractor: "unrar", Filebot: "filebot", FFmpeg: "ffmpeg", FFprobe: "ffprobe"},
		Filebot:  Filebot{Lang: "de", Format: "{plex}", NonStrict: true},
		Transfer: Transfer{Conflict: "skip"},
		IRC: IRC{Port: 6697, TLS: true, Insecure: true, Nick: "mwbot", SiteInvite: true,
			Bots: []string{"[BOT]"}},
		FTP: FTP{
			Port: 21, TLS: "explicit", InsecureSkipVerify: true, ProtectData: true, PassiveUseHost: true,
			TimeoutSec: 60, PollIntervalSec: 60, Connections: 1, MinFreeGB: 50,
			CompleteRegex: `(?i)\d+F\s*-\s*COMPLETE`,
			SkipDirs:      []string{"sample", "proof", "extras", "extra", "featurettes", "covers"},
			SkipFiles:     []string{"*.nfo", "*.nzb", "*.jpg", "*.png", "*-missing", "*.bad", "*.url", "*.diz"},
			ArchiveRoot:   "/_ARCHIVE",
			MaxAttempts:   50,
			RetryDelaySec: 30,
			SkipNuked:     true,
			StateFile:     "/config/downloads.json",
			Sections: []FTPSection{
				{Enabled: boolPtr(true), Remote: "/MOVIE-DE-1080p", Local: "Filme", Filters: []string{movieFilter}},
				{Enabled: boolPtr(false), Remote: "/MOVIE-DE-HEVC-4K", Local: "Filme-4K", Filters: []string{movieFilter}},
				{Enabled: boolPtr(false), Remote: "/TV-DE-720p", Local: "Serien", Filters: []string{`/(?i)(?=.*german)/`}},
				{Enabled: boolPtr(false), Remote: "/DOKU-DE-720p", Local: "Dokus", Filters: []string{`/(?i)(?=.*german)/`}},
			},
		},
		Web: Web{Listen: ":8080"},
		Library: Library{
			DB:       LibraryDB{Port: 3306, User: "mediawatcher", Name: "mediawatcher"},
			IMDbHour: 3, PlexHour: 4, Unrated: "grab", SeriesFromS01: true, UnknownSource: "bluray",
		},
	}
}

// Load liest die Datei (falls vorhanden) über die Defaults und wendet Env-Overrides an.
func Load(path string) (*Config, error) {
	c, err := LoadFile(path)
	if err != nil {
		return nil, err
	}
	ApplyEnv(c)
	return c, c.Validate()
}

// LoadFile liest nur Defaults + Datei, ohne Umgebungsvariablen und ohne Validierung
// (Grundlage zum Speichern aus der Oberfläche).
func LoadFile(path string) (*Config, error) {
	c := Default()
	if path != "" {
		b, err := os.ReadFile(path)
		switch {
		case err == nil:
			// Profile einzeln mergen, damit nicht gesetzte Encode-Felder Defaults behalten
			defProfiles := c.Profiles
			c.Profiles = nil
			c.Version = 0 // Dateien ohne Versionsangabe sind alt
			if err := json.Unmarshal(b, c); err != nil {
				return nil, fmt.Errorf("config %s: %w", path, err)
			}
			if err := mergeProfiles(c, b, defProfiles); err != nil {
				return nil, err
			}
			migrate(c)
		case os.IsNotExist(err):
			// Defaults verwenden
		default:
			return nil, err
		}
	}
	return c, nil
}

func mergeProfiles(c *Config, raw []byte, defs map[string]Profile) error {
	var probe struct {
		Profiles map[string]json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return err
	}
	out := map[string]Profile{}
	for k, v := range defs {
		out[k] = v
	}
	for name, msg := range probe.Profiles {
		base, ok := out[name]
		if !ok {
			base = Profile{Encode: defs["movie"].Encode}
		}
		if err := json.Unmarshal(msg, &base); err != nil {
			return fmt.Errorf("profil %s: %w", name, err)
		}
		out[name] = base
	}
	c.Profiles = out
	return nil
}

// ApplyEnv überträgt Umgebungsvariablen (Secrets, Overrides) in die Konfiguration.
func ApplyEnv(c *Config) {
	if v := os.Getenv("MW_TELEGRAM_TOKEN"); v != "" {
		c.Telegram.Token = v
	}
	if v := os.Getenv("MW_TELEGRAM_CHAT_ID"); v != "" {
		c.Telegram.ChatID = v
	}
	if v := os.Getenv("MW_WEB_PASSWORD"); v != "" {
		c.Web.Password = v
	}
	if v := os.Getenv("MW_WEB_LOGIN"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Web.Login = b
		}
	}
	if v := os.Getenv("MW_FTP_HOST"); v != "" {
		c.FTP.Host = v
	}
	if v := os.Getenv("MW_FTP_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			c.FTP.Port = p
		}
	}
	if v := os.Getenv("MW_FTP_USER"); v != "" {
		c.FTP.User = v
	}
	if v := os.Getenv("MW_FTP_PASS"); v != "" {
		c.FTP.Password = v
	}
	if v := os.Getenv("MW_FTP_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.FTP.Enabled = b
		}
	}
	if v := os.Getenv("MW_IRC_PASS"); v != "" {
		c.IRC.ServerPass = v
	}
	if v := os.Getenv("MW_IRC_FISH_KEY"); v != "" {
		c.IRC.FishKey = v
	}
	if v := os.Getenv("MW_IRC_NICKSERV_PASS"); v != "" {
		c.IRC.NickServPass = v
	}
	if v := os.Getenv("MW_LOG_LEVEL"); v != "" {
		c.LogLevel = v
	}
	if v := os.Getenv("MW_PROCESS_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Process.Enabled = b
		}
	}
	if v := os.Getenv("MW_LIBRARY_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Library.Enabled = b
		}
	}
	if v := os.Getenv("MW_DB_HOST"); v != "" {
		c.Library.DB.Host = v
	}
	if v := os.Getenv("MW_DB_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			c.Library.DB.Port = p
		}
	}
	if v := os.Getenv("MW_DB_USER"); v != "" {
		c.Library.DB.User = v
	}
	if v := os.Getenv("MW_DB_PASS"); v != "" {
		c.Library.DB.Password = v
	}
	if v := os.Getenv("MW_DB_NAME"); v != "" {
		c.Library.DB.Name = v
	}
	if v := os.Getenv("MW_PLEX_URL"); v != "" {
		c.Library.PlexURL = v
	}
	if v := os.Getenv("MW_PLEX_TOKEN"); v != "" {
		c.Library.PlexToken = v
	}
	if v := os.Getenv("MW_OMDB_KEY"); v != "" {
		c.Library.OMDbKey = v
	}
	if v := os.Getenv("MW_DRY_RUN"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.DryRun = b
		}
	}
}

func (c *Config) Validate() error {
	var errs []string
	c.Warnings = nil
	if c.WatchRoot == "" {
		errs = append(errs, "watch_root fehlt")
	}
	proc := c.Process.Enabled
	if proc && c.WorkDir == "" {
		errs = append(errs, "work_dir fehlt")
	}
	if proc && c.CompleteMarker == "" {
		errs = append(errs, "complete_marker fehlt")
	}
	if c.Workers < 1 {
		c.Workers = 1
	}
	if c.EncodeWorkers < 1 {
		c.EncodeWorkers = 1
	}
	// mindestens ein Worker muss frei bleiben, damit während Encodes weiter
	// entpackt und übertragen wird
	if c.Workers <= c.EncodeWorkers {
		c.Workers = c.EncodeWorkers + 1
	}
	if c.EncodeNice < 0 || c.EncodeNice > 19 {
		errs = append(errs, "encode_nice muss zwischen 0 und 19 liegen")
	}
	if c.ScanIntervalSec < 2 {
		c.ScanIntervalSec = 2
	}
	if proc {
		errs = append(errs, c.validateProcess()...)
	}
	if c.Web.Login && c.Web.Password == "" {
		c.Warnings = append(c.Warnings, "Login ist eingeschaltet, aber kein Passwort gesetzt (MW_WEB_PASSWORD) – Oberfläche bleibt ohne Anmeldung.")
	}
	if c.FTP.Enabled {
		f := &c.FTP
		if f.Host == "" || f.User == "" || f.Password == "" {
			// nicht fatal: Container startet, FTP bleibt aus, Oberfläche zeigt den Hinweis
			c.Warnings = append(c.Warnings, "FTP ist eingeschaltet, aber Host/User/Passwort fehlen (Variablen MW_FTP_HOST / MW_FTP_USER / MW_FTP_PASS) – FTP bleibt aus.")
			f.Enabled = false
		}
		if f.TLS != "explicit" && f.TLS != "none" {
			errs = append(errs, "ftp.tls muss explicit oder none sein")
		}
		if f.Connections < 1 {
			f.Connections = 1
		}
		if f.PollIntervalSec < 15 {
			f.PollIntervalSec = 15
		}
		if len(f.Sections) == 0 {
			// nicht fatal: Sections lassen sich in der Oberfläche eintragen
			c.Warnings = append(c.Warnings, "Keine Sections eingetragen – es wird nichts geladen (Einstellungen → Sections & Filter).")
		}
		for i, s := range f.Sections {
			if s.Remote == "" {
				errs = append(errs, fmt.Sprintf("ftp.sections[%d]: remote fehlt", i))
			}
			if !proc {
				if s.Local == "" || strings.ContainsAny(s.Local, `/\`) || s.Local == ".." {
					errs = append(errs, fmt.Sprintf("ftp.sections[%d]: local %q muss ein Ordnername sein", i, s.Local))
				}
			} else if _, ok := c.Sections[s.Local]; !ok {
				errs = append(errs, fmt.Sprintf("ftp.sections[%d]: local %q ist keine Section (sections)", i, s.Local))
			}
		}
	}
	if c.IRC.Enabled && (c.IRC.Server == "" || len(c.IRC.Channels) == 0 || c.IRC.Nick == "") {
		c.Warnings = append(c.Warnings, "IRC ist eingeschaltet, aber Server, Nick oder Channel fehlen – IRC bleibt aus (Einstellungen → Site & IRC).")
		c.IRC.Enabled = false
	}
	if l := &c.Library; l.Enabled {
		if l.DB.Host == "" || l.DB.User == "" || l.DB.Name == "" {
			c.Warnings = append(c.Warnings, "Bestand ist eingeschaltet, aber MariaDB-Host/User/Datenbank fehlen (MW_DB_HOST / MW_DB_USER / MW_DB_NAME) – Bestand bleibt aus.")
			l.Enabled = false
		}
		if l.DB.Port == 0 {
			l.DB.Port = 3306
		}
		if l.Unrated != "grab" && l.Unrated != "skip" {
			errs = append(errs, "library.unrated muss grab oder skip sein")
		}
		if l.UnknownSource != "bluray" && l.UnknownSource != "web" {
			errs = append(errs, "library.unknown_source muss bluray oder web sein")
		}
		if l.MinRating < 0 || l.MinRating > 10 {
			errs = append(errs, "library.min_rating muss zwischen 0 und 10 liegen")
		}
		if l.IMDbHour > 23 || l.PlexHour > 23 {
			errs = append(errs, "library: Stunde muss -1 (aus) oder 0–23 sein")
		}
	}
	errs = append(errs, c.validateSectionRules()...)
	if c.Telegram.Enabled && (c.Telegram.Token == "" || c.Telegram.ChatID == "") {
		errs = append(errs, "telegram aktiv, aber Token/Chat-ID fehlen (MW_TELEGRAM_TOKEN / MW_TELEGRAM_CHAT_ID)")
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("ungültige Konfiguration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// validateSectionRules prüft library.sections. Einträge zu Sections, die es nicht
// (mehr) gibt, sind nur ein Hinweis.
func (c *Config) validateSectionRules() []string {
	var errs []string
	known := map[string]bool{}
	for _, s := range c.FTP.Sections {
		known[s.Local] = true
	}
	if c.Process.Enabled {
		for s := range c.Sections {
			known[s] = true
		}
	}
	names := make([]string, 0, len(c.Library.Sections))
	for n := range c.Library.Sections {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		sr := c.Library.Sections[name]
		switch sr.Mode {
		case "", RulesGlobal, RulesOwn, RulesOff:
		default:
			errs = append(errs, fmt.Sprintf("library.sections[%q].mode muss global, own oder off sein", name))
		}
		ok := sr.Kind == ""
		for _, k := range SectionKinds {
			ok = ok || sr.Kind == k
		}
		if !ok {
			errs = append(errs, fmt.Sprintf("library.sections[%q].kind muss %s sein", name, strings.Join(SectionKinds, ", ")))
		}
		if sr.Mode == RulesOwn {
			if sr.Unrated != "" && sr.Unrated != "grab" && sr.Unrated != "skip" {
				errs = append(errs, fmt.Sprintf("library.sections[%q].unrated muss grab oder skip sein", name))
			}
			if sr.MinRating < 0 || sr.MinRating > 10 {
				errs = append(errs, fmt.Sprintf("library.sections[%q].min_rating muss zwischen 0 und 10 liegen", name))
			}
		}
		if len(known) > 0 && !known[name] {
			c.Warnings = append(c.Warnings, fmt.Sprintf("Bestand-Regeln für Section %q: diese Section gibt es nicht (mehr) – die Regeln greifen nicht.", name))
		}
	}
	return errs
}

// validateProcess prüft die Einstellungen des Moduls „Verarbeitung“.
func (c *Config) validateProcess() []string {
	var errs []string
	for sec, p := range c.Sections {
		if _, ok := c.Profiles[p]; !ok {
			errs = append(errs, fmt.Sprintf("section %q verweist auf unbekanntes Profil %q", sec, p))
		}
	}
	if c.Classify.Enabled {
		for kind, p := range c.Classify.KindProfiles {
			if _, ok := c.Profiles[p]; !ok {
				errs = append(errs, fmt.Sprintf("classify.kind_profiles %q verweist auf unbekanntes Profil %q", kind, p))
			}
		}
	}
	for name, p := range c.Profiles {
		if p.Dest == "" {
			errs = append(errs, fmt.Sprintf("profil %q: dest fehlt", name))
		}
		if p.DB != "TheMovieDB" && p.DB != "TheTVDB" {
			errs = append(errs, fmt.Sprintf("profil %q: db muss TheMovieDB oder TheTVDB sein", name))
		}
		switch p.Encode.Mode {
		case EncodeNever, EncodeX265, EncodeNVENC:
		default:
			errs = append(errs, fmt.Sprintf("profil %q: encode.mode %q ungültig (never|x265|nvenc)", name, p.Encode.Mode))
		}
	}
	if c.Transfer.Conflict != "skip" && c.Transfer.Conflict != "overwrite" {
		errs = append(errs, "transfer.conflict muss skip oder overwrite sein")
	}
	return errs
}

// UmaskValue liefert die konfigurierte umask als Zahl.
func (c *Config) UmaskValue() (int, bool) {
	if c.Umask == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(c.Umask, 8, 32)
	if err != nil {
		return 0, false
	}
	return int(v), true
}

// Clone liefert eine tiefe Kopie.
func (c *Config) Clone() *Config {
	b, _ := json.Marshal(c)
	out := &Config{}
	_ = json.Unmarshal(b, out)
	return out
}

// EnvLocked nennt Einstellungen, die per Umgebungsvariable festgelegt sind
// (die Web-Oberfläche kann sie dann nicht ändern).
func EnvLocked() map[string]string {
	m := map[string]string{}
	for k, v := range map[string]string{"ftp_enabled": "MW_FTP_ENABLED", "process_enabled": "MW_PROCESS_ENABLED", "dry_run": "MW_DRY_RUN", "web_login": "MW_WEB_LOGIN",
		"ftp_host": "MW_FTP_HOST", "ftp_port": "MW_FTP_PORT", "ftp_user": "MW_FTP_USER", "log_level": "MW_LOG_LEVEL",
		"library_enabled": "MW_LIBRARY_ENABLED", "db_host": "MW_DB_HOST", "db_port": "MW_DB_PORT", "db_user": "MW_DB_USER",
		"db_name": "MW_DB_NAME", "plex_url": "MW_PLEX_URL"} {
		if os.Getenv(v) != "" {
			m[k] = v
		}
	}
	return m
}

// Save schreibt die Konfiguration atomar. Passwörter und Tokens werden nie in die
// Datei geschrieben – die kommen aus Umgebungsvariablen. Die vorige Datei bleibt als .bak.
func Save(path string, c *Config) error {
	cp := c.Clone()
	cp.Telegram.Token = ""
	cp.Web.Password = ""
	cp.FTP.Password = ""
	cp.IRC.ServerPass = ""
	cp.IRC.NickServPass = ""
	cp.IRC.FishKey = ""
	cp.Library.DB.Password = ""
	cp.Library.PlexToken = ""
	cp.Library.OMDbKey = ""
	b, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(path+".bak", old, 0o666)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// migrate bringt ältere Dateien auf den aktuellen Stand, ohne Benutzerwerte zu verlieren.
func migrate(c *Config) {
	if c.Version >= currentVersion {
		return
	}
	d := Default()
	if c.FTP.MaxAttempts == 0 {
		c.FTP.MaxAttempts, c.FTP.RetryDelaySec = d.FTP.MaxAttempts, d.FTP.RetryDelaySec
	}
	if c.Version >= 2 {
		c.Subs.UntaggedIsDE = true
		c.Version = currentVersion
		return
	}
	// v2: neue Standard-Ausschlüsse (Extras, NFO, Bilder …) ergänzen
	c.FTP.SkipDirs = union(c.FTP.SkipDirs, d.FTP.SkipDirs)
	c.FTP.SkipFiles = union(c.FTP.SkipFiles, d.FTP.SkipFiles)
	if c.FTP.ArchiveRoot == "" {
		c.FTP.ArchiveRoot = d.FTP.ArchiveRoot
	}
	if c.FTP.MaxAttempts == 0 {
		c.FTP.MaxAttempts, c.FTP.RetryDelaySec = d.FTP.MaxAttempts, d.FTP.RetryDelaySec
	}
	// v3: Forced ohne Sprachkürzel = deutsch
	if c.Version < 3 {
		c.Subs.UntaggedIsDE = true
	}
	c.Version = currentVersion
}

func union(have, add []string) []string {
	seen := map[string]bool{}
	for _, h := range have {
		seen[strings.ToLower(h)] = true
	}
	out := append([]string{}, have...)
	for _, a := range add {
		if !seen[strings.ToLower(a)] {
			out = append(out, a)
		}
	}
	return out
}
