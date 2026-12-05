// Package ftp ist ein schlanker FTP/FTPS-Client (nur Standardbibliothek),
// ausgelegt auf glftpd: AUTH TLS, PROT P, PASV, LIST, RETR mit REST.
package ftp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	// TLS: "explicit" (AUTH TLS) oder "none"
	TLS string
	// Selbstsignierte Zertifikate akzeptieren (bei glftpd üblich)
	InsecureSkipVerify bool
	// Datenkanal verschlüsseln (PROT P). glftpd verlangt das meist.
	ProtectData bool
	// IP aus der PASV-Antwort ignorieren und die Host-Adresse nehmen (NAT-Sites)
	PassiveUseHost bool
	Timeout        time.Duration
}

type Client struct {
	cfg    Config
	conn   net.Conn
	tp     *textproto.Conn
	tlsCfg *tls.Config
	prot   bool
}

// Error ist eine FTP-Fehlerantwort (z.B. 550).
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("FTP %d: %s", e.Code, e.Msg) }

// IsUnretrievable: die Site verbietet den Download dieser Datei (glftpd noretrieve,
// "553 … is marked unretrievable") – Datei überspringen statt Release abbrechen.
func IsUnretrievable(err error) bool {
	var fe *Error
	if !errors.As(err, &fe) {
		return false
	}
	// Nur der ausdrückliche glftpd-Hinweis zählt. Andere 553 (Rechte, Credits, Pfad …)
	// sind echte Fehler und dürfen nicht stillschweigend übersprungen werden.
	return (fe.Code == 553 || fe.Code == 550) && strings.Contains(strings.ToLower(fe.Msg), "unretrievable")
}

// IsBusy: die Site lehnt wegen eines Limits ab, das sich von selbst wieder löst
// (glftpd: "You have reached your maximum simultaneous downloads allowed.",
// "Sorry, your account is restricted to N simultaneous logins." …). Warten und erneut versuchen.
func IsBusy(err error) bool {
	var fe *Error
	if !errors.As(err, &fe) {
		return false
	}
	m := strings.ToLower(fe.Msg)
	return fe.Code >= 400 && (strings.Contains(m, "simultaneous") || strings.Contains(m, "too many") ||
		strings.Contains(m, "maximum number of") || strings.Contains(m, "max_sim"))
}

// IsPermanent: 5xx-Antworten (nicht durch Wiederholen lösbar).
func IsPermanent(err error) bool {
	var fe *Error
	return errors.As(err, &fe) && fe.Code >= 500
}

func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Port == 0 {
		cfg.Port = 21
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	d := net.Dialer{Timeout: cfg.Timeout}
	raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, err
	}
	c := &Client{cfg: cfg, conn: raw, tp: textproto.NewConn(raw)}
	c.tlsCfg = &tls.Config{
		ServerName:         cfg.Host,
		InsecureSkipVerify: cfg.InsecureSkipVerify, //nolint:gosec // bewusst konfigurierbar
		ClientSessionCache: tls.NewLRUClientSessionCache(8),
		MinVersion:         tls.VersionTLS12,
	}
	ok := false
	defer func() {
		if !ok {
			raw.Close()
		}
	}()
	c.deadline()
	if _, _, err := c.tp.ReadResponse(220); err != nil {
		return nil, wrap(err)
	}
	if strings.EqualFold(cfg.TLS, "explicit") {
		if _, err := c.cmd(234, "AUTH TLS"); err != nil {
			return nil, fmt.Errorf("AUTH TLS: %w", err)
		}
		tc := tls.Client(raw, c.tlsCfg)
		c.deadline()
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, fmt.Errorf("TLS-Handshake: %w", err)
		}
		c.conn = tc
		c.tp = textproto.NewConn(tc)
	}
	if err := c.login(); err != nil {
		return nil, err
	}
	ok = true
	return c, nil
}

func (c *Client) login() error {
	code, err := c.cmdAny("USER %s", c.cfg.User)
	if err != nil {
		return fmt.Errorf("USER: %w", err)
	}
	if code == 331 {
		if _, err := c.cmd(230, "PASS %s", c.cfg.Password); err != nil {
			return fmt.Errorf("Login fehlgeschlagen: %w", err)
		}
	} else if code != 230 {
		return fmt.Errorf("USER: unerwartete Antwort %d", code)
	}
	if c.conn != nil && strings.EqualFold(c.cfg.TLS, "explicit") {
		if _, err := c.cmd(200, "PBSZ 0"); err != nil {
			return fmt.Errorf("PBSZ: %w", err)
		}
		prot := "C"
		if c.cfg.ProtectData {
			prot = "P"
		}
		if _, err := c.cmd(200, "PROT %s", prot); err != nil {
			return fmt.Errorf("PROT %s: %w", prot, err)
		}
		c.prot = c.cfg.ProtectData
	}
	if _, err := c.cmd(200, "TYPE I"); err != nil {
		return fmt.Errorf("TYPE I: %w", err)
	}
	return nil
}

func (c *Client) deadline() { _ = c.conn.SetDeadline(time.Now().Add(c.cfg.Timeout)) }

func wrap(err error) error {
	var pe *textproto.Error
	if errors.As(err, &pe) {
		return &Error{Code: pe.Code, Msg: pe.Msg}
	}
	return err
}

// cmd sendet ein Kommando und erwartet einen Antwortcode (z.B. 2 = 2xx, 227 = genau).
func (c *Client) cmd(expect int, format string, args ...any) (string, error) {
	c.deadline()
	id, err := c.tp.Cmd(format, args...)
	if err != nil {
		return "", err
	}
	c.tp.StartResponse(id)
	defer c.tp.EndResponse(id)
	_, msg, err := c.tp.ReadResponse(expect)
	return msg, wrap(err)
}

func (c *Client) cmdAny(format string, args ...any) (int, error) {
	c.deadline()
	id, err := c.tp.Cmd(format, args...)
	if err != nil {
		return 0, err
	}
	c.tp.StartResponse(id)
	defer c.tp.EndResponse(id)
	code, _, err := c.tp.ReadResponse(0)
	if err != nil {
		var pe *textproto.Error
		if errors.As(err, &pe) && pe.Code < 400 {
			return pe.Code, nil
		}
	}
	return code, wrap(err)
}

func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	_ = c.conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = c.tp.Cmd("QUIT")
	return c.conn.Close()
}

// Site sendet "SITE <cmd>" (z.B. INVITE nick) und liefert die Antwort.
func (c *Client) Site(cmd string) (string, error) {
	return c.cmd(2, "SITE %s", cmd)
}

func (c *Client) Noop() error { _, err := c.cmd(200, "NOOP"); return err }

var pasvRe = regexp.MustCompile(`(\d+),(\d+),(\d+),(\d+),(\d+),(\d+)`)

func (c *Client) pasv() (string, error) {
	msg, err := c.cmd(227, "PASV")
	if err != nil {
		return "", err
	}
	m := pasvRe.FindStringSubmatch(msg)
	if m == nil {
		return "", fmt.Errorf("PASV-Antwort unlesbar: %s", msg)
	}
	p1, _ := strconv.Atoi(m[5])
	p2, _ := strconv.Atoi(m[6])
	host := strings.Join(m[1:5], ".")
	if c.cfg.PassiveUseHost || host == "0.0.0.0" {
		host, _, _ = net.SplitHostPort(c.conn.RemoteAddr().String())
	}
	return net.JoinHostPort(host, strconv.Itoa(p1*256+p2)), nil
}

// dataConn öffnet den Datenkanal und sendet das Kommando. Der Aufrufer muss den
// Reader schließen; Close() wartet auf die 226-Antwort.
func (c *Client) dataConn(ctx context.Context, command string) (io.ReadCloser, error) {
	addr, err := c.pasv()
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: c.cfg.Timeout}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("Datenverbindung %s: %w", addr, err)
	}
	c.deadline()
	id, err := c.tp.Cmd("%s", command)
	if err != nil {
		raw.Close()
		return nil, err
	}
	c.tp.StartResponse(id)
	if _, _, err := c.tp.ReadResponse(1); err != nil {
		c.tp.EndResponse(id)
		raw.Close()
		return nil, wrap(err)
	}
	var conn net.Conn = raw
	if c.prot {
		conn = tls.Client(raw, c.tlsCfg) // Handshake beim ersten Read
	}
	return &dataReader{c: c, id: id, conn: conn, timeout: c.cfg.Timeout}, nil
}

type dataReader struct {
	c       *Client
	id      uint
	conn    net.Conn
	timeout time.Duration
	closed  bool
}

func (r *dataReader) Read(p []byte) (int, error) {
	_ = r.conn.SetReadDeadline(time.Now().Add(r.timeout))
	return r.conn.Read(p)
}

func (r *dataReader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.conn.Close()
	defer r.c.tp.EndResponse(r.id)
	r.c.deadline()
	_, _, err := r.c.tp.ReadResponse(2)
	return wrap(err)
}

// Entry ist ein Eintrag aus LIST.
type Entry struct {
	Name  string
	Size  int64
	IsDir bool
	Time  time.Time
}

// List liefert den Inhalt eines Verzeichnisses (ohne . und ..).
//
// Erst CWD, dann LIST: glftpd liefert bei "LIST <fehlender Pfad>" nur eine leere Liste,
// CWD dagegen ein 550 – so ist ein fehlender Ordner als Fehler erkennbar (IsPermanent).
func (c *Client) List(ctx context.Context, path string) ([]Entry, error) {
	if _, err := c.cmd(250, "CWD %s", path); err != nil {
		return nil, err
	}
	r, err := c.dataConn(ctx, "LIST -a")
	if err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(r)
	cerr := r.Close()
	if rerr != nil {
		return nil, rerr
	}
	if cerr != nil {
		return nil, cerr
	}
	return ParseList(string(b), time.Now()), nil
}

// Size eines Remote-Files (SIZE-Kommando).
func (c *Client) Size(path string) (int64, error) {
	msg, err := c.cmd(213, "SIZE %s", path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(msg), 10, 64)
}

// Retr lädt path ab offset in w. Liefert die übertragenen Bytes.
func (c *Client) Retr(ctx context.Context, path string, offset int64, w io.Writer) (int64, error) {
	if offset > 0 {
		if _, err := c.cmd(350, "REST %d", offset); err != nil {
			return 0, fmt.Errorf("REST: %w", err)
		}
	}
	r, err := c.dataConn(ctx, "RETR "+path)
	if err != nil {
		return 0, err
	}
	buf := make([]byte, 1<<20)
	n, cpErr := copyCtx(ctx, w, r, buf)
	clErr := r.Close()
	if cpErr != nil {
		return n, cpErr
	}
	return n, clErr
}

func copyCtx(ctx context.Context, w io.Writer, r io.Reader, buf []byte) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := r.Read(buf)
		if n > 0 {
			wn, werr := w.Write(buf[:n])
			total += int64(wn)
			if werr != nil {
				return total, werr
			}
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// ── LIST-Parser (Unix-Format, wie glftpd) ────────────────────────────────────

var listRe = regexp.MustCompile(`^([\-dlbcps])[rwxsStT\-]{9}\S*\s+\d+\s+\S+\s+\S+\s+(\d+)\s+(\w{3})\s+(\d{1,2})\s+(\d{1,2}:\d{2}|\d{4})\s(.+)$`)

var months = map[string]time.Month{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}

func ParseList(s string, now time.Time) []Entry {
	var out []Entry
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, "\r")
		m := listRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[6]
		if m[1] == "l" {
			if i := strings.Index(name, " -> "); i >= 0 {
				name = name[:i]
			}
		}
		if name == "." || name == ".." {
			continue
		}
		size, _ := strconv.ParseInt(m[2], 10, 64)
		out = append(out, Entry{Name: name, Size: size, IsDir: m[1] == "d", Time: parseTime(m[3], m[4], m[5], now)})
	}
	return out
}

func parseTime(mon, day, yt string, now time.Time) time.Time {
	mo, ok := months[strings.ToLower(mon)]
	if !ok {
		return time.Time{}
	}
	d, _ := strconv.Atoi(day)
	if strings.Contains(yt, ":") {
		parts := strings.SplitN(yt, ":", 2)
		h, _ := strconv.Atoi(parts[0])
		mi, _ := strconv.Atoi(parts[1])
		t := time.Date(now.Year(), mo, d, h, mi, 0, 0, time.UTC)
		if t.After(now.Add(48 * time.Hour)) {
			t = t.AddDate(-1, 0, 0)
		}
		return t
	}
	y, _ := strconv.Atoi(yt)
	return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
}
