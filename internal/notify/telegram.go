// Package notify verschickt Telegram-Nachrichten.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
		if err := n.post(ctx, text); err != nil {
			n.log.Warn("Telegram fehlgeschlagen", "err", err)
		}
	}()
}

// apiBase: für Tests austauschbar
var apiBase = "https://api.telegram.org"

// Test schickt sofort eine Testnachricht – auch wenn Telegram ausgeschaltet ist – und
// liefert Telegrams Fehlertext (z. B. "chat not found", "Unauthorized").
func (n *Notifier) Test(ctx context.Context) error {
	if n.cfg.Token == "" || n.cfg.ChatID == "" {
		return errors.New("Token oder Chat-ID fehlt (MW_TELEGRAM_TOKEN / MW_TELEGRAM_CHAT_ID)")
	}
	an := func(b bool) string {
		if b {
			return "an"
		}
		return "aus"
	}
	return n.post(ctx, fmt.Sprintf("🔔 Testnachricht – Telegram funktioniert.\nFehler melden: %s · Erfolge melden: %s",
		an(n.cfg.Enabled), an(n.cfg.Enabled && n.cfg.NotifySuccess)))
}

func (n *Notifier) post(ctx context.Context, text string) error {
	form := url.Values{"chat_id": {n.cfg.ChatID}, "text": {"[media-watcher] " + text}}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, n.cfg.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return n.hide(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := n.client.Do(req)
	if err != nil {
		return n.hide(err) // Fehler von net/http enthält die URL samt Token
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var ans struct {
		Description string `json:"description"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(b, &ans) == nil && ans.Description != "" {
		return fmt.Errorf("Telegram antwortet %d: %s", resp.StatusCode, ans.Description)
	}
	return fmt.Errorf("Telegram antwortet %d", resp.StatusCode)
}

// hide entfernt den Token aus Fehlertexten.
func (n *Notifier) hide(err error) error {
	if n.cfg.Token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), n.cfg.Token, "***"))
}
