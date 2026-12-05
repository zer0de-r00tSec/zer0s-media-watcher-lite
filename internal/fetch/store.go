package fetch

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
	Waiting     Status = "waiting" // passt zum Filter, auf der Site noch nicht komplett
	Queued      Status = "queued"
	Downloading Status = "downloading"
	Verifying   Status = "verifying"
	Done        Status = "done"
	Failed      Status = "failed"
	DryRun      Status = "dryrun"  // nur angezeigt, nicht geladen
	Skipped     Status = "skipped" // Bestand: Dupe, Rating, Genre … (Grund in Note)
)

type Download struct {
	ID        string `json:"id"` // Local/Name
	Local     string `json:"local"`
	Remote    string `json:"remote"` // Release-Pfad auf der Site
	Name      string `json:"name"`
	Status    Status `json:"status"`
	Note      string `json:"note,omitempty"`
	Error     string `json:"error,omitempty"`
	Bytes     int64  `json:"bytes"`
	Total     int64  `json:"total"`
	Files     int    `json:"files"`
	FilesDone int    `json:"files_done"`
	SpeedBps  int64  `json:"speed_bps"`
	Attempts  int    `json:"attempts"`
	Repairs   int    `json:"repairs,omitempty"`
	// Entscheidung des Bestands (leer = noch nicht geprüft). Overwrite: Upgrade/REPACK –
	// die Verarbeitung ersetzt vorhandene Zieldateien.
	Decision   string    `json:"decision,omitempty"`
	Overwrite  bool      `json:"overwrite,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

func (d Download) Percent() int {
	if d.Total <= 0 {
		return 0
	}
	p := int(d.Bytes * 100 / d.Total)
	if p > 100 {
		p = 100
	}
	return p
}

type fileState struct {
	Downloads []*Download         `json:"downloads"`
	Baseline  map[string][]string `json:"baseline"` // Remote-Section -> beim ersten Start vorhandene Releases
}

type Store struct {
	mu        sync.Mutex
	path      string
	downloads map[string]*Download
	baseline  map[string]map[string]bool
	dirty     time.Time
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, downloads: map[string]*Download{}, baseline: map[string]map[string]bool{}}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(b) > 0 {
		var fs fileState
		if err := json.Unmarshal(b, &fs); err != nil {
			return nil, err
		}
		for _, d := range fs.Downloads {
			s.downloads[d.ID] = d
		}
		for sec, names := range fs.Baseline {
			m := map[string]bool{}
			for _, n := range names {
				m[n] = true
			}
			s.baseline[sec] = m
		}
	}
	return s, nil
}

// HasBaseline: wurde die Section schon einmal erfasst?
func (s *Store) HasBaseline(section string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.baseline[section]
	return ok
}

// SetBaseline ersetzt die Liste der zu ignorierenden Releases einer Section.
func (s *Store) SetBaseline(section string, names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	s.baseline[section] = m
	s.saveLocked()
}

func (s *Store) InBaseline(section, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseline[section][name]
}

// PruneBaseline entfernt Einträge, die nicht mehr auf der Site liegen.
func (s *Store) PruneBaseline(section string, present map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for n := range s.baseline[section] {
		if !present[n] {
			delete(s.baseline[section], n)
			changed = true
		}
	}
	if changed {
		s.saveLocked()
	}
}

func (s *Store) Get(id string) (Download, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.downloads[id]
	if !ok {
		return Download{}, false
	}
	return *d, true
}

func (s *Store) Put(d Download) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d.UpdatedAt = time.Now()
	cp := d
	s.downloads[d.ID] = &cp
	s.saveLocked()
}

func (s *Store) Update(id string, fn func(*Download)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.downloads[id]
	if !ok {
		return
	}
	fn(d)
	d.UpdatedAt = time.Now()
	s.saveLocked()
}

// Progress aktualisiert nur die Zähler und speichert höchstens alle 10 s.
func (s *Store) Progress(id string, fn func(*Download)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.downloads[id]
	if !ok {
		return
	}
	fn(d)
	if time.Since(s.dirty) > 10*time.Second {
		s.dirty = time.Now()
		s.saveLocked()
	}
}

func (s *Store) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.downloads, id)
	s.saveLocked()
}

func (s *Store) List() []Download {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Download, 0, len(s.downloads))
	for _, d := range s.downloads {
		out = append(out, *d)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	return out
}

// Recover setzt unterbrochene Downloads wieder auf queued (Fortsetzung per REST).
func (s *Store) Recover() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.downloads {
		if d.Status == Downloading || d.Status == Verifying {
			d.Status = Queued
			d.Note = "wird fortgesetzt"
		}
	}
	s.saveLocked()
}

func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	fs := fileState{Baseline: map[string][]string{}}
	for _, d := range s.downloads {
		fs.Downloads = append(fs.Downloads, d)
	}
	sort.Slice(fs.Downloads, func(a, b int) bool { return fs.Downloads[a].ID < fs.Downloads[b].ID })
	for sec, m := range s.baseline {
		names := make([]string, 0, len(m))
		for n := range m {
			names = append(names, n)
		}
		sort.Strings(names)
		fs.Baseline[sec] = names
	}
	b, err := json.MarshalIndent(fs, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0o777)
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o666) == nil {
		_ = os.Rename(tmp, s.path)
	}
}
