package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"media-watcher/internal/config"
	"media-watcher/internal/state"
)

// Manager scannt WATCH_ROOT, erkennt fertige Releases und verteilt sie auf Worker.
//
// Bewusst Polling statt Dateisystem-Events: läuft identisch auf SMB/NFS/FUSE
// (Unraid-User-Shares), verpasst nach einem Neustart nichts und braucht keine
// externe Bibliothek. Ein Scan liest nur zwei Verzeichnisebenen.
type Manager struct {
	cfg   *config.Config
	store *state.Store
	pipe  *Pipeline
	log   *slog.Logger

	queue  chan string
	rescan chan struct{}

	mu      sync.Mutex
	queued  map[string]bool
	pending map[string]pendingInfo
	lastRun time.Time
}

type pendingInfo struct {
	snap  snapshot
	since time.Time
}

func NewManager(cfg *config.Config, store *state.Store, pipe *Pipeline, log *slog.Logger) *Manager {
	return &Manager{
		cfg: cfg, store: store, pipe: pipe, log: log,
		queue:   make(chan string, 10000),
		rescan:  make(chan struct{}, 1),
		queued:  map[string]bool{},
		pending: map[string]pendingInfo{},
	}
}

func (m *Manager) Run(ctx context.Context) {
	for _, id := range m.store.RecoverInterrupted() {
		m.log.Info("setze unterbrochenen Job fort", "job", id)
		m.enqueue(id)
	}
	var wg sync.WaitGroup
	for i := 0; i < m.cfg.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-m.queue:
					m.mu.Lock()
					delete(m.queued, id)
					m.mu.Unlock()
					m.pipe.Process(ctx, id)
				}
			}
		}()
	}
	t := time.NewTicker(time.Duration(m.cfg.ScanIntervalSec) * time.Second)
	defer t.Stop()
	m.Scan()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-t.C:
			m.Scan()
		case <-m.rescan:
			m.Scan()
		}
	}
}

func (m *Manager) enqueue(id string) {
	m.mu.Lock()
	if m.queued[id] {
		m.mu.Unlock()
		return
	}
	m.queued[id] = true
	m.mu.Unlock()
	m.queue <- id
}

// TriggerScan löst sofort einen Scan aus (Web-Oberfläche).
func (m *Manager) TriggerScan() {
	select {
	case m.rescan <- struct{}{}:
	default:
	}
}

func (m *Manager) LastScan() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastRun
}

// Scan sucht Releases mit Complete-Marker und reiht stabile davon ein.
func (m *Manager) Scan() {
	now := time.Now()
	seen := map[string]bool{}
	sections := make([]string, 0, len(m.cfg.Sections))
	for s := range m.cfg.Sections {
		sections = append(sections, s)
	}
	sort.Strings(sections)

	for _, section := range sections {
		secDir := filepath.Join(m.cfg.WatchRoot, section)
		entries, err := os.ReadDir(secDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				m.log.Warn("Section nicht lesbar", "section", section, "err", err)
			}
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			relDir := filepath.Join(secDir, e.Name())
			marker, markerTime := findMarker(relDir, m.cfg.CompleteMarker)
			if marker == "" {
				continue
			}
			id := section + "/" + e.Name()
			seen[id] = true

			if job, ok := m.store.Get(id); ok {
				switch job.Status {
				case state.Queued, state.Running, state.Failed:
					continue // läuft / wartet auf manuellen Retry
				default:
					// done/ignored/dryrun: nur neu starten, wenn der Marker neuer ist
					if !markerTime.After(job.FinishedAt) {
						continue
					}
				}
			}

			snap, err := dirSnapshot(relDir)
			if err != nil {
				continue
			}
			m.mu.Lock()
			p, ok := m.pending[id]
			if !ok || p.snap != snap {
				m.pending[id] = pendingInfo{snap: snap, since: now}
				m.mu.Unlock()
				continue
			}
			ready := now.Sub(p.since) >= time.Duration(m.cfg.SettleSec)*time.Second
			if ready {
				delete(m.pending, id)
			}
			m.mu.Unlock()
			if !ready {
				continue
			}

			m.log.Info("Release komplett", "job", id, "marker", marker)
			m.store.Put(state.Job{
				ID: id, Section: section, Name: e.Name(), Dir: relDir, Marker: marker,
				Status: state.Queued, Step: "wartet", CreatedAt: now,
			})
			m.enqueue(id)
		}
	}
	m.mu.Lock()
	for id := range m.pending {
		if !seen[id] {
			delete(m.pending, id)
		}
	}
	m.lastRun = now
	m.mu.Unlock()
}

func findMarker(dir, marker string) (string, time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", time.Time{}
	}
	for _, e := range entries {
		if e.IsDir() && isMarker(e.Name(), marker) {
			var t time.Time
			if info, err := e.Info(); err == nil {
				t = info.ModTime()
			}
			return e.Name(), t
		}
	}
	return "", time.Time{}
}

// Retry setzt einen Job zurück in die Warteschlange.
func (m *Manager) Retry(id string, overwrite bool) error {
	job, ok := m.store.Get(id)
	if !ok {
		return errors.New("Job unbekannt")
	}
	if job.Status == state.Running || job.Status == state.Queued {
		return errors.New("Job läuft bereits")
	}
	if _, err := os.Stat(job.Dir); err != nil {
		if !hasFiles(filepath.Join(m.cfg.WorkDir, safeName(job.Section+"__"+job.Name))) {
			return errors.New("Release-Ordner existiert nicht mehr")
		}
	}
	m.store.Update(id, func(j *state.Job) {
		j.Status = state.Queued
		j.Step = "wartet"
		j.Overwrite = overwrite
	})
	m.enqueue(id)
	return nil
}

// Forget entfernt einen Job aus der Liste (Dateien bleiben unberührt).
func (m *Manager) Forget(id string) error {
	job, ok := m.store.Get(id)
	if !ok {
		return nil
	}
	if job.Status == state.Running || job.Status == state.Queued {
		return errors.New("Job läuft – erst nach Ende entfernbar")
	}
	m.store.Delete(id)
	return nil
}
