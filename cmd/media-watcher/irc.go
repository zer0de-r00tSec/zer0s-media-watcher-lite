package main

import (
	"context"
	"log/slog"
	"regexp"
	"strings"

	"media-watcher/internal/config"
	"media-watcher/internal/fetch"
	"media-watcher/internal/irc"
)

func startIRC(ctx context.Context, cfg *config.Config, dl *fetch.Manager, log *slog.Logger) (*irc.Client, error) {
	ic := cfg.IRC
	parser, err := irc.NewParser(ic.NewRegex, ic.CompleteRegex, ic.Bots)
	if err != nil {
		return nil, err
	}
	var chans []irc.Channel
	for _, c := range ic.Channels {
		f := strings.Fields(c)
		if len(f) == 0 {
			continue
		}
		ch := irc.Channel{Name: f[0]}
		if len(f) > 1 {
			ch.Key = f[1]
		}
		chans = append(chans, ch)
	}
	var invite func(context.Context) error
	if ic.SiteInvite {
		invite = func(ctx context.Context) error {
			out, err := dl.SiteCommand(ctx, "INVITE "+ic.Nick)
			if err == nil {
				log.Info("SITE INVITE gesendet", "antwort", strings.TrimSpace(out))
			}
			return err
		}
	}
	client := irc.New(irc.Config{Server: ic.Server, Port: ic.Port, TLS: ic.TLS, Insecure: ic.Insecure,
		Nick: ic.Nick, ServerPass: ic.ServerPass, NickServPass: ic.NickServPass, Channels: chans,
		ConnectCommands: ic.ConnectCommands, FishKey: ic.FishKey}, log,
		func(channel, from, text string) {
			ev, ok := parser.ParseText(text)
			switch {
			case ok && parser.IsBot(from):
				dl.AnnounceFrom(from, ev.Type, ev.Section, ev.Release)
			case ok:
				dl.NoteRaw(from, irc.StripFormatting(text), "Absender ist nicht als Announce-Bot eingetragen")
			case parser.IsBot(from) && looksLikeAnnounce(text):
				dl.NoteRaw(from, irc.StripFormatting(text), "Format nicht erkannt")
			}
		}, invite)
	go client.Run(ctx)
	log.Info("IRC aktiv", "server", ic.Server, "channels", len(chans))
	return client, nil
}

var announceWords = regexp.MustCompile(`(?i)\b(NEU|NEW|KOMPLETT|COMPLETE)\b`)

// looksLikeAnnounce: vom Bot, sieht nach NEU/KOMPLETT aus, passt aber nicht zum Muster.
func looksLikeAnnounce(text string) bool { return announceWords.MatchString(irc.StripFormatting(text)) }
