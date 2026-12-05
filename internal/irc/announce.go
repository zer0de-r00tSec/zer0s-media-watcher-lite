// Package irc liest Announce-Zeilen eines Site-Bots aus einem IRC-Channel.
package irc

import (
	"fmt"
	"regexp"
	"strings"
)

// Event ist ein erkannter Announce.
type Event struct {
	Type    string // "new" oder "complete"
	Section string
	Release string
}

// Parser erkennt Announces über Regex mit den Gruppen (?P<section>) und (?P<release>).
type Parser struct {
	newRe, completeRe *regexp.Regexp
	bots              map[string]bool
}

// Standard für das Format
// [NEU] :: [DOKU-DE-720p] :: [Release]   /   [KOMPLETT] :: [DOKU-DE-720p] :: [Release] 17F - …
const (
	DefaultNew      = `\[(?:NEU|NEW)\]\s*::\s*\[(?P<section>[^\]]+)\]\s*::\s*\[(?P<release>[^\]]+)\]`
	DefaultComplete = `\[(?:KOMPLETT|COMPLETE)\]\s*::\s*\[(?P<section>[^\]]+)\]\s*::\s*\[(?P<release>[^\]]+)\]`
)

func NewParser(newRe, completeRe string, bots []string) (*Parser, error) {
	if newRe == "" {
		newRe = DefaultNew
	}
	if completeRe == "" {
		completeRe = DefaultComplete
	}
	p := &Parser{bots: map[string]bool{}}
	var err error
	if p.newRe, err = compile(newRe); err != nil {
		return nil, fmt.Errorf("IRC-Muster NEU: %w", err)
	}
	if p.completeRe, err = compile(completeRe); err != nil {
		return nil, fmt.Errorf("IRC-Muster KOMPLETT: %w", err)
	}
	for _, b := range bots {
		if b = normNick(b); b != "" {
			p.bots[b] = true
		}
	}
	return p, nil
}

func compile(s string) (*regexp.Regexp, error) {
	re, err := regexp.Compile(s)
	if err != nil {
		return nil, err
	}
	if re.SubexpIndex("section") < 0 || re.SubexpIndex("release") < 0 {
		return nil, fmt.Errorf("Gruppen (?P<section>…) und (?P<release>…) fehlen")
	}
	return re, nil
}

// IsBot: Absender ist als Announce-Bot eingetragen (oder keine Bots eingetragen).
func (p *Parser) IsBot(from string) bool {
	return len(p.bots) == 0 || p.bots[normNick(from)]
}

// normNick: Präfixe entfernen, die kein Teil eines Nicks sein können – z.B. vom
// ZNC-Modul crypt (NickPrefix "." oder "*") oder Modus-Zeichen (@, +, ~ …).
func normNick(n string) string {
	return strings.ToLower(strings.TrimLeft(strings.TrimSpace(n), ".*~&@%+!:"))
}

// Parse prüft eine Channel-Nachricht. from = Nick des Absenders.
func (p *Parser) Parse(from, text string) (Event, bool) {
	if !p.IsBot(from) {
		return Event{}, false
	}
	return p.ParseText(text)
}

// ParseText prüft nur den Text (ohne Absender).
func (p *Parser) ParseText(text string) (Event, bool) {
	text = StripFormatting(text)
	for _, c := range []struct {
		typ string
		re  *regexp.Regexp
	}{{"complete", p.completeRe}, {"new", p.newRe}} {
		if m := c.re.FindStringSubmatch(text); m != nil {
			ev := Event{Type: c.typ,
				Section: strings.TrimSpace(m[c.re.SubexpIndex("section")]),
				Release: strings.TrimSpace(m[c.re.SubexpIndex("release")])}
			if ev.Section != "" && ev.Release != "" && !strings.ContainsAny(ev.Release, " /\\") {
				return ev, true
			}
		}
	}
	return Event{}, false
}

var colorRe = regexp.MustCompile(`\x03(?:\d{1,2}(?:,\d{1,2})?)?`)

// StripFormatting entfernt mIRC-Farben und Formatierung.
func StripFormatting(s string) string {
	s = colorRe.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch r {
		case '\x02', '\x0f', '\x16', '\x1d', '\x1f', '\x1e', '\x11':
			return -1
		}
		return r
	}, s)
}
