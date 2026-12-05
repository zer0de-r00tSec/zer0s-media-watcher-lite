// Package fetch lädt passende Releases per FTP(S) von der Site.
package fetch

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Filter entspricht einem FTPRush-Allow-Filter. Go-Regex kennt keine Lookaheads,
// darum wird /(?i)(?=.*german)(?=.*202[0-9])(?!.*subbed)/ zerlegt in
// "alle müssen passen" (?=…) und "keiner darf passen" (?!…).
type Filter struct {
	Source  string
	require []*regexp.Regexp
	forbid  []*regexp.Regexp
}

var flagRe = regexp.MustCompile(`^\(\?[a-zA-Z]+\)`)

// ParseFilter akzeptiert:
//   - FTPRush-Zeilen:  var %AllowFilterMovies = /(?i)(?=.*german)(?=.*bluray)/
//   - /…/ mit Flags:   /(?=.*german)/i
//   - normale Go-Regex: (?i)german.*1080p
//
// Platzhalter: {YEAR} = aktuelles Jahr, {LASTYEAR} = Vorjahr.
func ParseFilter(src string, now time.Time) (*Filter, error) {
	s := strings.TrimSpace(src)
	if i, j := strings.Index(s, "/"), strings.LastIndex(s, "/"); i >= 0 && j > i && (i == 0 || strings.Contains(s[:i], "=")) {
		flags := strings.TrimSpace(s[j+1:])
		s = s[i+1 : j]
		if strings.Contains(flags, "i") {
			s = "(?i)" + s
		}
	}
	s = strings.ReplaceAll(s, "{YEAR}", strconv.Itoa(now.Year()))
	s = strings.ReplaceAll(s, "{LASTYEAR}", strconv.Itoa(now.Year()-1))

	flags := ""
	for {
		m := flagRe.FindString(s)
		if m == "" {
			break
		}
		flags += m
		s = s[len(m):]
	}
	f := &Filter{Source: src}
	for strings.HasPrefix(s, "(?=") || strings.HasPrefix(s, "(?!") {
		end, err := closingParen(s)
		if err != nil {
			return nil, fmt.Errorf("Filter %q: %w", src, err)
		}
		neg := s[2] == '!'
		inner := strings.TrimPrefix(s[3:end], ".*")
		re, err := regexp.Compile(flags + inner)
		if err != nil {
			return nil, fmt.Errorf("Filter %q: %w", src, err)
		}
		if neg {
			f.forbid = append(f.forbid, re)
		} else {
			f.require = append(f.require, re)
		}
		s = s[end+1:]
	}
	rest := strings.TrimSpace(s)
	rest = strings.TrimPrefix(rest, "^")
	if rest != "" && rest != ".*" && rest != ".+" {
		re, err := regexp.Compile(flags + rest)
		if err != nil {
			return nil, fmt.Errorf("Filter %q: %w (Lookaheads nur am Anfang erlaubt)", src, err)
		}
		f.require = append(f.require, re)
	}
	if len(f.require) == 0 && len(f.forbid) == 0 {
		return nil, fmt.Errorf("Filter %q ist leer", src)
	}
	return f, nil
}

// closingParen findet die zur öffnenden Klammer an Position 0 passende schließende.
func closingParen(s string) (int, error) {
	depth := 0
	inClass := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case inClass:
			if c == ']' {
				inClass = false
			}
		case c == '[':
			inClass = true
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("Klammer nicht geschlossen")
}

func (f *Filter) Match(name string) bool {
	for _, r := range f.require {
		if !r.MatchString(name) {
			return false
		}
	}
	for _, r := range f.forbid {
		if r.MatchString(name) {
			return false
		}
	}
	return true
}

// Rule = Filter einer Section: mindestens ein Allow-Filter passt, kein Exclude passt.
type Rule struct {
	Allow   []*Filter
	Exclude []*regexp.Regexp
}

func (r Rule) Match(name string) bool {
	for _, e := range r.Exclude {
		if e.MatchString(name) {
			return false
		}
	}
	if len(r.Allow) == 0 {
		return true
	}
	for _, f := range r.Allow {
		if f.Match(name) {
			return true
		}
	}
	return false
}
