package fetch

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"media-watcher/internal/release"
)

// sectionByLocal sucht die Section zum lokalen Ordner (so steht sie im Bestand).
func (m *Manager) sectionByLocal(local string) (section, bool) {
	for _, s := range m.sections {
		if strings.EqualFold(s.cfg.Local, local) {
			return s, true
		}
	}
	return section{}, false
}

// ForceLoad lädt ein Release ohne Bestandsprüfung („trotzdem laden“). Ist es noch nicht
// in der Download-Liste (z. B. nur im Bestand vermerkt), wird es neu angelegt.
func (m *Manager) ForceLoad(local, name, reason string) error {
	if m.cfg.DryRun {
		return errors.New("im DRY-RUN wird nichts geladen")
	}
	sec, ok := m.sectionByLocal(local)
	if !ok {
		return fmt.Errorf("Section %q ist im FTP-Teil nicht eingerichtet oder aus", local)
	}
	if reason == "" {
		reason = "von Hand: trotzdem laden"
	}
	id := sec.cfg.Local + "/" + name
	d, known := m.store.Get(id)
	if known {
		switch d.Status {
		case Queued, Downloading, Verifying:
			return errors.New("läuft bereits")
		case Done:
			return errors.New("schon geladen")
		}
		m.store.Update(id, func(x *Download) {
			x.Status, x.Error, x.Note = Queued, "", reason
			x.Decision, x.Overwrite = reason, false
			x.FinishedAt = time.Time{}
		})
	} else {
		m.store.Put(Download{ID: id, Local: sec.cfg.Local, Remote: path.Join(sec.cfg.Remote, name), Name: name,
			Status: Queued, Note: reason, Decision: reason, CreatedAt: time.Now()})
	}
	m.log.Info("trotzdem laden", "release", name, "section", sec.cfg.Local)
	m.enqueue(id)
	return nil
}

// SeasonReleases sucht in der Section auf der Site die übrigen Folgen derselben Staffel.
// Gibt es einen passenden Staffel-Pack, kommt nur dieser zurück. Pro Folge wird ein
// Release gewählt: bevorzugt gleiche Gruppe und Auflösung wie das Ausgangs-Release,
// sonst eines, das zum Section-Filter passt. Das Ausgangs-Release selbst ist nicht dabei.
func (m *Manager) SeasonReleases(ctx context.Context, local, name string) ([]string, error) {
	sec, ok := m.sectionByLocal(local)
	if !ok {
		return nil, fmt.Errorf("Section %q ist im FTP-Teil nicht eingerichtet oder aus", local)
	}
	orig := release.Parse(name)
	if orig.Season == 0 || orig.Norm == "" {
		return nil, errors.New("keine Staffel im Namen erkannt")
	}
	c, err := m.dialFn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	entries, err := c.List(ctx, sec.cfg.Remote)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", sec.cfg.Remote, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir {
			names = append(names, e.Name)
		}
	}
	return pickSeason(orig, names, sec.rule.Match, m.cfg.FTP.SkipNuked), nil
}

// pickSeason wählt aus den Namen einer Section die Releases derselben Staffel.
func pickSeason(orig release.Info, names []string, match func(string) bool, skipNuked bool) []string {
	score := func(in release.Info) int {
		s := 0
		if strings.EqualFold(in.Group, orig.Group) {
			s += 2
		}
		if in.Res == orig.Res {
			s++
		}
		return s
	}
	best := map[int]release.Info{} // Folge -> Release (0 = Pack)
	for _, n := range names {
		if n == orig.Name || (skipNuked && (strings.HasPrefix(n, "[") || strings.HasPrefix(n, "("))) {
			continue
		}
		in := release.Parse(n)
		if in.Norm != orig.Norm || in.Season != orig.Season {
			continue
		}
		sc := score(in)
		if sc < 3 && !match(n) {
			continue // fremde Gruppe/Auflösung nur, wenn der Section-Filter passt
		}
		if cur, ok := best[in.Episode]; !ok || sc > score(cur) {
			best[in.Episode] = in
		}
	}
	if p, ok := best[0]; ok {
		return []string{p.Name}
	}
	eps := make([]int, 0, len(best))
	for e := range best {
		if e != orig.Episode {
			eps = append(eps, e)
		}
	}
	sort.Ints(eps)
	out := make([]string, 0, len(eps))
	for _, e := range eps {
		out = append(out, best[e].Name)
	}
	return out
}
