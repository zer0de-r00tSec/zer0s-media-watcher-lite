// Package notify verschickt Telegram-Nachrichten.
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"media-watcher/internal/config"
)

type Notifier struct {
	cfg    config.Telegram
	client *http.Client
	log    *slog.Logger
}

func New(cfg config.Telegram, log *slog.Logger) *Notifier {
	return &Notifier{cfg: cfg, client: &http.Client{Timeout: 15 * time.Second}, log: log}
}

func (n *Notifier) Error(msg string) { n.send("❌ " + msg) }
func (n *Notifier) Success(msg string) {
	if n.cfg.NotifySuccess {
		n.send("✅ " + msg)
	}
}

func (n *Notifier) send(text string) {
	if n == nil || !n.cfg.Enabled {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		form := url.Values{"chat_id": {n.cfg.ChatID}, "text": {"[media-watcher] " + text}}
		endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", n.cfg.Token)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := n.client.Do(req)
		if err != nil {
			// Token nie loggen: Fehler von net/http enthält die URL
			n.log.Warn("Telegram fehlgeschlagen", "err", strings.ReplaceAll(err.Error(), n.cfg.Token, "***"))
			return
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			n.log.Warn("Telegram antwortet mit Fehler", "status", resp.StatusCode)
		}
	}()
}
