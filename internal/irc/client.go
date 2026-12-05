package irc

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Server          string
	Port            int
	TLS             bool
	Insecure        bool
	Nick            string
	User            string
	ServerPass      string
	NickServPass    string
	Channels        []Channel
	ConnectCommands []string // rohe IRC-Befehle nach dem Login, z.B. "PRIVMSG bot :!invite x"
	FishKey         string   // FiSH/Blowfish-Schlüssel für verschlüsselte Channels ("cbc:" für CBC)
}

// RawLine: empfangene Channel-Zeile (Debug-Ansicht).
type RawLine struct {
	Time      time.Time
	Channel   string
	From      string
	Text      string
	Wanted    bool
	Encrypted bool
	Problem   string
}

type Channel struct {
	Name string
	Key  string
}

// Client hält die Verbindung, verbindet bei Abbruch neu und meldet Channel-Nachrichten.
type Client struct {
	cfg    Config
	log    *slog.Logger
	onMsg  func(channel, from, text string)
	invite func(ctx context.Context) error // optional: SITE INVITE vor dem Join

	mu        sync.Mutex
	conn      net.Conn
	connected bool
	joined    map[string]bool
	lastErr   string
	lastMsg   time.Time
	raw       []RawLine
}

// Raw liefert die letzten Channel-Zeilen, neueste zuerst.
func (c *Client) Raw() []RawLine {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]RawLine, len(c.raw))
	for i, r := range c.raw {
		out[len(c.raw)-1-i] = r
	}
	return out
}

func (c *Client) addRaw(r RawLine) {
	r.Time = time.Now()
	c.mu.Lock()
	c.raw = append(c.raw, r)
	if len(c.raw) > 300 {
		c.raw = c.raw[len(c.raw)-300:]
	}
	c.mu.Unlock()
}

func New(cfg Config, log *slog.Logger, onMsg func(channel, from, text string), invite func(ctx context.Context) error) *Client {
	if cfg.Port == 0 {
		cfg.Port = 6697
	}
	if cfg.User == "" {
		cfg.User = cfg.Nick
	}
	return &Client{cfg: cfg, log: log.With("modul", "irc"), onMsg: onMsg, invite: invite, joined: map[string]bool{}}
}

// Status für die Oberfläche.
type Status struct {
	Connected bool
	Joined    []string
	LastErr   string
	LastMsg   time.Time
}

func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{Connected: c.connected, LastErr: c.lastErr, LastMsg: c.lastMsg}
	for ch := range c.joined {
		s.Joined = append(s.Joined, ch)
	}
	return s
}

func (c *Client) Run(ctx context.Context) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := c.session(ctx)
		c.mu.Lock()
		c.connected = false
		c.joined = map[string]bool{}
		if err != nil && ctx.Err() == nil {
			c.lastErr = err.Error()
		}
		c.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		c.log.Warn("IRC getrennt, verbinde neu", "err", err, "in", backoff)
		if time.Since(start) > 5*time.Minute {
			backoff = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Minute {
			backoff *= 2
		}
	}
}

func (c *Client) send(format string, args ...any) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("nicht verbunden")
	}
	line := fmt.Sprintf(format, args...)
	_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_, err := conn.Write([]byte(line + "\r\n"))
	return err
}

func (c *Client) session(ctx context.Context) error {
	addr := net.JoinHostPort(c.cfg.Server, strconv.Itoa(c.cfg.Port))
	d := net.Dialer{Timeout: 30 * time.Second}
	var conn net.Conn
	var err error
	if c.cfg.TLS {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: c.cfg.Server,
			InsecureSkipVerify: c.cfg.Insecure, MinVersion: tls.VersionTLS12}) //nolint:gosec
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if c.cfg.ServerPass != "" {
		c.send("PASS %s", c.cfg.ServerPass)
	}
	nick := c.cfg.Nick
	c.send("NICK %s", nick)
	c.send("USER %s 0 * :%s", c.cfg.User, c.cfg.User)

	r := bufio.NewReaderSize(conn, 16384)
	registered := false
	for {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		m := parseLine(strings.TrimRight(line, "\r\n"))
		switch m.cmd {
		case "PING":
			c.send("PONG :%s", m.trailing())
		case "001":
			// beim BNC (ZNC) gilt dessen Nick, nicht der aus der Config
			if len(m.params) > 0 && m.params[0] != "" {
				nick = m.params[0]
			}
			registered = true
			c.mu.Lock()
			c.connected = true
			c.lastErr = ""
			c.mu.Unlock()
			c.log.Info("IRC verbunden", "server", c.cfg.Server, "nick", nick)
			go c.afterLogin(ctx)
		case "433": // Nick belegt
			if !registered {
				nick += "_"
				c.send("NICK %s", nick)
			}
		case "NICK":
			if strings.EqualFold(m.nick(), nick) {
				nick = m.trailing()
			}
		case "JOIN":
			if strings.EqualFold(m.nick(), nick) {
				c.markJoined(m.trailingOrParam(0))
			}
		case "366", "332": // Ende der NAMES-Liste / Topic: wir sind im Channel (BNC-Replay)
			if len(m.params) > 1 {
				c.markJoined(m.params[1])
			}
		case "PART":
			if strings.EqualFold(m.nick(), nick) {
				c.mu.Lock()
				delete(c.joined, strings.ToLower(m.trailingOrParam(0)))
				c.mu.Unlock()
			}
		case "KICK":
			if len(m.params) > 1 && m.params[1] == nick {
				ch := m.params[0]
				c.mu.Lock()
				delete(c.joined, strings.ToLower(ch))
				c.mu.Unlock()
				c.log.Warn("aus Channel gekickt, betrete neu", "channel", ch)
				go func() { time.Sleep(10 * time.Second); c.join(ch) }()
			}
		case "INVITE":
			c.join(m.trailing())
		case "471", "473", "474", "475": // voll, invite-only, gebannt, falscher Key
			msg := strings.Join(m.params[1:], " ") + " " + m.trailing()
			c.mu.Lock()
			c.lastErr = "Join verweigert: " + strings.TrimSpace(msg)
			c.mu.Unlock()
			c.log.Warn("Join verweigert", "info", msg)
		case "PRIVMSG", "NOTICE":
			if len(m.params) == 0 || !(strings.HasPrefix(m.params[0], "#") || strings.HasPrefix(m.params[0], "&")) {
				continue
			}
			ch, text := m.params[0], m.trailing()
			rl := RawLine{Channel: ch, From: m.nick(), Wanted: c.wanted(ch)}
			if IsEncrypted(text) {
				rl.Encrypted = true
				if c.cfg.FishKey == "" {
					rl.Problem = "verschlüsselt (FiSH) – kein Schlüssel eingetragen"
				} else if dec, err := FishDecrypt(c.cfg.FishKey, text); err != nil {
					rl.Problem = "verschlüsselt – " + err.Error()
				} else {
					text = dec
				}
			}
			rl.Text = StripFormatting(text)
			if len(rl.Text) > 300 {
				rl.Text = rl.Text[:300] + "…"
			}
			c.addRaw(rl)
			if rl.Wanted && rl.Problem == "" {
				c.mu.Lock()
				c.lastMsg = time.Now()
				c.mu.Unlock()
				c.onMsg(ch, m.nick(), text)
			}
		case "ERROR":
			return fmt.Errorf("Server: %s", m.trailing())
		}
	}
}

func (c *Client) afterLogin(ctx context.Context) {
	if c.cfg.NickServPass != "" {
		c.send("PRIVMSG NickServ :IDENTIFY %s", c.cfg.NickServPass)
		time.Sleep(3 * time.Second)
	}
	for _, cmd := range c.cfg.ConnectCommands {
		if cmd = strings.TrimSpace(cmd); cmd != "" {
			c.send("%s", cmd)
		}
	}
	if c.invite != nil {
		if err := c.invite(ctx); err != nil {
			c.log.Warn("SITE INVITE fehlgeschlagen", "err", err)
		} else {
			time.Sleep(3 * time.Second)
		}
	}
	time.Sleep(2 * time.Second) // BNC spielt Channels nach dem Login nach
	for _, ch := range c.cfg.Channels {
		c.mu.Lock()
		in := c.joined[strings.ToLower(ch.Name)]
		c.mu.Unlock()
		if !in {
			c.join(ch.Name)
		}
	}
}

// wanted: nur die konfigurierten Channels werden mitgelesen (der BNC kann in mehr sein).
func (c *Client) wanted(ch string) bool {
	if !strings.HasPrefix(ch, "#") && !strings.HasPrefix(ch, "&") {
		return false
	}
	for _, x := range c.cfg.Channels {
		if strings.EqualFold(x.Name, ch) {
			return true
		}
	}
	return false
}

func (c *Client) markJoined(ch string) {
	if !c.wanted(ch) {
		return
	}
	k := strings.ToLower(ch)
	c.mu.Lock()
	already := c.joined[k]
	c.joined[k] = true
	c.mu.Unlock()
	if !already {
		c.log.Info("lese Channel mit", "channel", ch)
	}
}

func (c *Client) join(name string) {
	for _, ch := range c.cfg.Channels {
		if strings.EqualFold(ch.Name, name) {
			if ch.Key != "" {
				c.send("JOIN %s %s", ch.Name, ch.Key)
			} else {
				c.send("JOIN %s", ch.Name)
			}
			return
		}
	}
}

type message struct {
	prefix string
	cmd    string
	params []string
	trail  string
	hasTr  bool
}

func (m message) trailing() string {
	if m.hasTr {
		return m.trail
	}
	if len(m.params) > 0 {
		return m.params[len(m.params)-1]
	}
	return ""
}

func (m message) trailingOrParam(i int) string {
	if len(m.params) > i {
		return m.params[i]
	}
	return m.trail
}

func (m message) nick() string {
	if i := strings.IndexByte(m.prefix, '!'); i >= 0 {
		return m.prefix[:i]
	}
	return m.prefix
}

func parseLine(line string) message {
	var m message
	if strings.HasPrefix(line, "@") { // IRCv3-Tags
		if i := strings.IndexByte(line, ' '); i >= 0 {
			line = line[i+1:]
		}
	}
	if strings.HasPrefix(line, ":") {
		i := strings.IndexByte(line, ' ')
		if i < 0 {
			return m
		}
		m.prefix, line = line[1:i], line[i+1:]
	}
	if i := strings.Index(line, " :"); i >= 0 {
		m.trail, m.hasTr = line[i+2:], true
		line = line[:i]
	}
	f := strings.Fields(line)
	if len(f) > 0 {
		m.cmd = strings.ToUpper(f[0])
		m.params = f[1:]
	}
	return m
}
