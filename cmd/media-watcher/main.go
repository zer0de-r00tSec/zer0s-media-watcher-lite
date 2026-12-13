// media-watcher: erkennt fertige FTPRush-Releases, entpackt, encodiert optional,
// benennt per Filebot um und verschiebt sie über das LAN in die Plex-Bibliothek.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/fetch"
	"media-watcher/internal/irc"
	"media-watcher/internal/library"
	"media-watcher/internal/logbuf"
	"media-watcher/internal/notify"
	"media-watcher/internal/pipeline"
	"media-watcher/internal/state"
	"media-watcher/internal/web"
)

var (
	version   = "dev"
	buildDate = "" // Build-Zeit (per -ldflags), leer = unbekannt
)

// logBanner schreibt bei jedem Start (auch nach „Einstellungen übernehmen“) einen
// gut sichtbaren Block mit der laufenden Version ins Log.
func logBanner(log *slog.Logger) {
	v := version
	if len(v) > 7 && !strings.Contains(v, ".") {
		v = v[:7] // Git-Commit kurz, wie oben in der Oberfläche
	}
	line := "════════════════════════════════════════"
	log.Info(line)
	log.Info("  media-watcher lite · Version " + v)
	if buildDate != "" {
		log.Info("  gebaut " + buildDate)
	}
	log.Info(line)
}

var (
	logLevel   *slog.LevelVar // aktuelles Log-Level, in der Oberfläche umschaltbar
	forceDebug bool
)

const exampleConfig = "/usr/share/media-watcher/config.example.json"

func main() {
	// Unterbefehl: media-watcher config … (für install.sh)
	if len(os.Args) > 1 && os.Args[1] == "config" {
		os.Exit(configCmd(os.Args[2:]))
	}
	cfgPath := flag.String("config", envOr("MW_CONFIG", "/config/config.json"), "Pfad zur Konfiguration")
	dry := flag.Bool("dry-run", false, "nichts verändern, nur Plan loggen")
	debug := flag.Bool("debug", os.Getenv("MW_DEBUG") == "1", "ausführliches Logging")
	check := flag.Bool("check", false, "Konfiguration und Tools prüfen und beenden")
	flag.Parse()

	ring := logbuf.New(5000)
	level := new(slog.LevelVar) // wird nach dem Laden der Config gesetzt (log_level)
	if *debug {
		level.Set(slog.LevelDebug)
	}
	sinks := []io.Writer{os.Stdout, ring}
	logFile := filepath.Join(filepath.Dir(*cfgPath), "media-watcher.log")
	if f, err := ring.Persist(logFile, 10<<20); err == nil {
		sinks = append(sinks, f)
	}
	log := slog.New(slog.NewTextHandler(io.MultiWriter(sinks...), &slog.HandlerOptions{Level: level}))

	// Erster Start: Beispiel-Config anlegen (dry_run ist dort aktiv -> nichts passiert)
	if _, err := os.Stat(*cfgPath); os.IsNotExist(err) {
		if b, err := os.ReadFile(exampleConfig); err == nil {
			if err := os.WriteFile(*cfgPath, b, 0o666); err == nil {
				log.Warn("Keine Konfiguration gefunden – Beispiel angelegt (DRY-RUN aktiv)", "pfad", *cfgPath)
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logLevel = level
	forceDebug = *debug
	licenseDone := false
	// Neustart-Schleife: Speichern in der Oberfläche startet den Dienst intern neu
	for {
		restart := run(ctx, runOpts{cfgPath: *cfgPath, dry: *dry, check: *check, log: log, ring: ring, license: !licenseDone})
		licenseDone = true
		if !restart || ctx.Err() != nil {
			log.Info("beendet")
			return
		}
		log.Info("Konfiguration wird neu geladen")
	}
}

type runOpts struct {
	cfgPath string
	dry     bool
	check   bool
	license bool
	log     *slog.Logger
	ring    *logbuf.Ring
}

// run startet alle Dienste und liefert true, wenn neu gestartet werden soll.
func run(parent context.Context, o runOpts) bool {
	log := o.log
	logBanner(log)
	cfg, err := config.Load(o.cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if o.dry {
		cfg.DryRun = true
	}
	if forceDebug {
		logLevel.Set(slog.LevelDebug)
	} else {
		logLevel.Set(web.ParseLevel(cfg.LogLevel))
	}
	o.ring.SetMaxAge(time.Duration(cfg.LogTage) * 24 * time.Hour)
	for _, w := range cfg.Warnings {
		log.Warn(w)
	}
	if cfg.Tools.Extractor == "auto" || cfg.Tools.Extractor == "" {
		cfg.Tools.Extractor = "unrar"
		if _, err := exec.LookPath("unrar"); err != nil {
			if _, err := exec.LookPath("unar"); err == nil {
				cfg.Tools.Extractor = "unar"
			}
		}
	}
	if u, ok := cfg.UmaskValue(); ok {
		setUmask(u)
	}
	proc := cfg.Process.Enabled
	if proc && !checkTools(cfg, log) && !cfg.DryRun {
		log.Error("Modul Verarbeitung ist an, aber Programme fehlen – install.sh → Module, oder Verarbeitung ausschalten (MW_PROCESS_ENABLED=false)")
		os.Exit(3)
	}
	if !proc {
		log.Info("Modul Verarbeitung aus – reiner Downloader", "fertig_ordner", cfg.DoneRoot)
	}
	if o.license && proc {
		importFilebotLicense(cfg.Tools.Filebot, filepath.Dir(cfg.StateFile), log)
	}
	if o.check {
		log.Info("Konfiguration OK")
		os.Exit(0)
	}

	if proc {
		if err := os.MkdirAll(cfg.WorkDir, 0o777); err != nil {
			log.Error("Ordner nicht anlegbar", "dir", cfg.WorkDir, "err", err)
			os.Exit(1)
		}
	}
	// incoming/ und die Section-Ordner anlegen – aber nur, wenn das Volume darüber
	// existiert (sonst würde ein fehlender Mount im Container-Dateisystem landen)
	parentDir := filepath.Dir(filepath.Clean(cfg.WatchRoot))
	if _, err := os.Stat(parentDir); err != nil {
		log.Error("Download-Volume nicht erreichbar – Pfad-Zuordnung im Template prüfen", "dir", parentDir, "err", err)
		os.Exit(1)
	}
	var dirs []string
	if proc {
		for sec := range cfg.Sections {
			dirs = append(dirs, filepath.Join(cfg.WatchRoot, sec))
		}
	} else {
		dirs = append(dirs, cfg.WatchRoot)
		if cfg.DoneRoot != "" {
			dirs = append(dirs, cfg.DoneRoot)
		}
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); os.IsNotExist(err) {
			if err := os.MkdirAll(d, 0o777); err != nil {
				log.Error("Ordner nicht anlegbar", "dir", d, "err", err)
				os.Exit(1)
			}
			log.Info("Ordner angelegt", "dir", d)
		}
	}

	store, err := state.Open(cfg.StateFile)
	if err != nil {
		log.Error("Status-Datei", "err", err)
		os.Exit(1)
	}
	n := notify.New(cfg.Telegram, log)
	pipe := pipeline.New(cfg, store, log, n)
	mgr := pipeline.NewManager(cfg, store, pipe, log)

	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	var lib *library.Library
	libDone := make(chan struct{})
	if cfg.Library.Enabled {
		lib = newLibrary(cfg, log)
		go func() { defer close(libDone); lib.Run(ctx) }()
		log.Info("Bestand aktiv", "mariadb", cfg.Library.DB.Host, "plex", cfg.Library.PlexURL != "")
	} else {
		close(libDone)
	}

	var dl *fetch.Manager
	dlDone := make(chan struct{})
	if cfg.FTP.Enabled {
		dst, err := fetch.OpenStore(cfg.FTP.StateFile)
		if err != nil {
			log.Error("Download-Status", "err", err)
			os.Exit(1)
		}
		dl, err = fetch.NewManager(cfg, dst, log, n)
		if err != nil {
			log.Error("FTP-Konfiguration", "err", err)
			os.Exit(2)
		}
		if proc {
			pipe.SetRepairer(dl)
		}
		if lib != nil {
			dl.SetGate(gate{lib})
		}
		go func() { defer close(dlDone); dl.Run(ctx) }()
		log.Info("FTP aktiv", "host", cfg.FTP.Host, "dry_run", cfg.DryRun)
	} else {
		close(dlDone)
	}

	var ircc *irc.Client
	if cfg.IRC.Enabled && dl != nil {
		ircc, err = startIRC(ctx, cfg, dl, log)
		if err != nil {
			log.Error("IRC-Konfiguration", "err", err)
		}
	} else if cfg.IRC.Enabled {
		log.Warn("IRC ist an, aber FTP ist aus – Announces werden ignoriert")
	}

	rs := newRestarter(store, dl)
	srv := &http.Server{Addr: cfg.Web.Listen,
		Handler:           web.New(cfg, o.cfgPath, store, mgr, dl, ircc, rs, o.ring, log, version).WithLogLevel(logLevel).WithLibrary(lib).Handler(),
		ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Info("Web-Oberfläche", "listen", cfg.Web.Listen)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("Webserver", "err", err)
		}
	}()
	go rs.watch(ctx, cancel, log)

	log.Info("media-watcher gestartet", "version", version, "watch_root", cfg.WatchRoot,
		"sections", len(cfg.FTP.Sections), "verarbeitung", cfg.Process.Enabled, "dry_run", cfg.DryRun)
	if proc {
		mgr.Run(ctx)
	} else {
		<-ctx.Done()
	}
	<-dlDone
	<-libDone

	shutdown, c2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer c2()
	_ = srv.Shutdown(shutdown)
	return rs.requested()
}

func checkTools(cfg *config.Config, log *slog.Logger) bool {
	ok := true
	needEncode := false
	for _, p := range cfg.Profiles {
		if p.Encode.Mode != config.EncodeNever {
			needEncode = true
		}
	}
	tools := map[string]string{"extractor": cfg.Tools.Extractor, "filebot": cfg.Tools.Filebot}
	if needEncode {
		tools["ffmpeg"] = cfg.Tools.FFmpeg
		tools["ffprobe"] = cfg.Tools.FFprobe
	}
	for name, bin := range tools {
		if _, err := exec.LookPath(bin); err != nil {
			log.Error("Programm nicht gefunden", "tool", name, "pfad", bin)
			ok = false
		}
	}
	return ok
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
