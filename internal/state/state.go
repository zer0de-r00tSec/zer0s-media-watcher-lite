// Package state hält den Status aller Releases und speichert ihn atomar als JSON.
package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Status string

const (
	Queued  Status = "queued"
	Running Status = "running"
	Done    Status = "done"
	Failed  Status = "failed"
	Ignored Status = "ignored"
	DryRun  Status = "dryrun"
)

type Job struct {
	ID         string    `json:"id"` // Section/ReleaseName
	Section    string    `json:"section"`
	Name       string    `json:"name"`
	Dir        string    `json:"dir"`
	Marker     string    `json:"marker"`
	Kind       string    `json:"kind"`
	Profile    string    `json:"profile"`
	Status     Status    `json:"status"`
	Step       string    `json:"step"`
	Error      string    `json:"error,omitempty"`
	Warning    string    `json:"warning,omitempty"`
	Attempts   int       `json:"attempts"`
	Overwrite  bool      `json:"overwrite,omitempty"` // einmalig Zieldateien überschreiben (Retry-Option)
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	Result     []string  `json:"result,omitempty"` // Zielpfade
}

type Store struct {
	mu   sync.Mutex
	path string
	jobs map[string]*Job
}

func Open(path string) (*Store, error) {
	s := &Store{path: path, jobs: map[string]*Job{}}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(b) > 0 {
		var list []*Job
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, err
		}
		for _, j := range list {
			s.jobs[j.ID] = j
		}
	}
	return s, nil
}

// RecoverInterrupted setzt Jobs, die beim letzten Beenden liefen, wieder auf queued.
func (s *Store) RecoverInterrupted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, j := range s.jobs {
		if j.Status == Running || j.Status == Queued {
			j.Status = Queued
			j.Step = "wieder aufgenommen"
			ids = append(ids, j.ID)
		}
	}
	sort.Strings(ids)
	s.saveLocked()
	return ids
}

func (s *Store) Get(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// Put legt einen Job an oder ersetzt ihn.
func (s *Store) Put(j Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.UpdatedAt = time.Now()
	cp := j
	s.jobs[j.ID] = &cp
	s.saveLocked()
}

// Update ändert einen Job über eine Funktion.
func (s *Store) Update(id string, fn func(*Job)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return
	}
	fn(j)
	j.UpdatedAt = time.Now()
	s.saveLocked()
}

func (s *Store) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, id)
	s.saveLocked()
}

// List liefert alle Jobs, neueste zuerst.
func (s *Store) List() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	return out
}

func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	list := make([]*Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		list = append(list, j)
	}
	sort.Slice(list, func(a, b int) bool { return list[a].ID < list[b].ID })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0o777)
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o666); err != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}
