package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"media-watcher/internal/fetch"
	"media-watcher/internal/state"
)

// restarter startet den Dienst neu, sobald nichts mehr läuft (oder sofort, wenn erzwungen).
type restarter struct {
	store *state.Store
	dl    *fetch.Manager

	mu     sync.Mutex
	want   bool
	force  bool
	signal chan struct{}
}

func newRestarter(store *state.Store, dl *fetch.Manager) *restarter {
	return &restarter{store: store, dl: dl, signal: make(chan struct{}, 1)}
}

// Request merkt einen Neustart vor.
func (r *restarter) Request(force bool) {
	r.mu.Lock()
	r.want = true
	r.force = r.force || force
	r.mu.Unlock()
	select {
	case r.signal <- struct{}{}:
	default:
	}
}

// Pending: Neustart vorgemerkt, wartet auf laufende Jobs.
func (r *restarter) Pending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.want
}

func (r *restarter) requested() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.want
}

// Busy: laufende Verarbeitung oder Downloads.
func (r *restarter) Busy() bool {
	for _, j := range r.store.List() {
		if j.Status == state.Running {
			return true
		}
	}
	if r.dl != nil {
		for _, d := range r.dl.Store().List() {
			if d.Status == fetch.Downloading || d.Status == fetch.Verifying {
				return true
			}
		}
	}
	return false
}

func (r *restarter) watch(ctx context.Context, cancel context.CancelFunc, log *slog.Logger) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.signal:
		case <-t.C:
		}
		r.mu.Lock()
		want, force := r.want, r.force
		r.mu.Unlock()
		if !want {
			continue
		}
		if force || !r.Busy() {
			if force {
				log.Warn("Neustart erzwungen – laufende Jobs werden danach fortgesetzt")
			}
			// kurz warten, damit der Browser die Bestätigungsseite noch abrufen kann
			select {
			case <-ctx.Done():
			case <-time.After(1500 * time.Millisecond):
			}
			cancel()
			return
		}
	}
}
