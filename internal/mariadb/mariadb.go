// Package mariadb ist ein kleiner MariaDB/MySQL-Client nur mit der Standardbibliothek.
//
// Er kann genau das, was media-watcher braucht: Anmeldung mit mysql_native_password
// (Standard bei MariaDB), Text-Abfragen (COM_QUERY) mit Platzhaltern, die hier im
// Client sicher eingesetzt werden, und einen kleinen Verbindungs-Pool.
// Kein TLS – gedacht für eine Datenbank im eigenen LAN.
package mariadb

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	Database string
	// Zeitlimit für Verbindungsaufbau und jede einzelne Abfrage (Standard 30 s)
	Timeout time.Duration
	// höchstens so viele Verbindungen gleichzeitig (Standard 4)
	MaxConns int
}

// Error ist eine Fehlermeldung des Servers (ERR-Paket).
type Error struct {
	Code  uint16
	State string
	Msg   string
}

func (e *Error) Error() string { return fmt.Sprintf("MariaDB %d (%s): %s", e.Code, e.State, e.Msg) }

// Field ist ein Wert aus einer Ergebniszeile (Textprotokoll: alles kommt als Text).
type Field struct {
	V    string
	Null bool
}

type Row []Field

func (r Row) Str(i int) string { return r[i].V }
func (r Row) Int(i int) int64 {
	n, _ := strconv.ParseInt(r[i].V, 10, 64)
	return n
}
func (r Row) Float(i int) float64 {
	f, _ := strconv.ParseFloat(r[i].V, 64)
	return f
}

type Result struct {
	Columns      []string
	Rows         []Row
	AffectedRows int64
	LastInsertID int64
}

// DB ist ein Pool von Verbindungen. Sicher für parallele Nutzung.
type DB struct {
	cfg  Config
	idle chan *conn
	sem  chan struct{}
	once sync.Once
}

func Open(cfg Config) *DB {
	if cfg.Port == 0 {
		cfg.Port = 3306
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 4
	}
	return &DB{cfg: cfg, idle: make(chan *conn, cfg.MaxConns), sem: make(chan struct{}, cfg.MaxConns)}
}

// Close schließt alle freien Verbindungen.
func (db *DB) Close() {
	for {
		select {
		case c := <-db.idle:
			c.close()
		default:
			return
		}
	}
}

func (db *DB) get(ctx context.Context) (*conn, error) {
	select {
	case db.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case c := <-db.idle:
		return c, nil
	default:
	}
	c, err := dial(ctx, db.cfg)
	if err != nil {
		<-db.sem
		return nil, err
	}
	return c, nil
}

func (db *DB) put(c *conn, broken bool) {
	if broken {
		c.close()
	} else {
		select {
		case db.idle <- c:
		default:
			c.close()
		}
	}
	<-db.sem
}

// Ping prüft die Verbindung.
func (db *DB) Ping(ctx context.Context) error {
	_, err := db.Query(ctx, "SELECT 1")
	return err
}

// Exec führt eine Anweisung ohne Ergebniszeilen aus.
func (db *DB) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	return db.Query(ctx, query, args...)
}

// Query führt eine Abfrage aus. Platzhalter "?" werden durch die Argumente ersetzt
// (sicher maskiert). Bei einer abgerissenen Verbindung wird einmal neu verbunden.
func (db *DB) Query(ctx context.Context, query string, args ...any) (Result, error) {
	q, err := Interpolate(query, args...)
	if err != nil {
		return Result{}, err
	}
	for try := 0; ; try++ {
		c, err := db.get(ctx)
		if err != nil {
			return Result{}, err
		}
		res, err := c.query(ctx, q)
		var se *Error
		broken := err != nil && !errors.As(err, &se)
		db.put(c, broken)
		if broken && try == 0 && c.reused && ctx.Err() == nil {
			continue // alte Verbindung vom Server getrennt (wait_timeout) – neu versuchen
		}
		return res, err
	}
}

// WithConn gibt eine feste Verbindung für mehrere zusammenhängende Anweisungen.
func (db *DB) WithConn(ctx context.Context, fn func(q func(query string, args ...any) (Result, error)) error) error {
	c, err := db.get(ctx)
	if err != nil {
		return err
	}
	broken := false
	err = fn(func(query string, args ...any) (Result, error) {
		s, err := Interpolate(query, args...)
		if err != nil {
			return Result{}, err
		}
		r, err := c.query(ctx, s)
		var se *Error
		if err != nil && !errors.As(err, &se) {
			broken = true
		}
		return r, err
	})
	db.put(c, broken)
	return err
}

// ── Platzhalter ──────────────────────────────────────────────────────────────

// Interpolate setzt Argumente für "?" ein. Strings werden für den Standard-SQL-Modus
// (Backslash-Escapes an) maskiert.
func Interpolate(query string, args ...any) (string, error) {
	if len(args) == 0 {
		return query, nil
	}
	var b strings.Builder
	b.Grow(len(query) + 16*len(args))
	n := 0
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch != '?' {
			b.WriteByte(ch)
			continue
		}
		if n >= len(args) {
			return "", errors.New("mariadb: mehr Platzhalter als Argumente")
		}
		if err := writeValue(&b, args[n]); err != nil {
			return "", err
		}
		n++
	}
	if n != len(args) {
		return "", errors.New("mariadb: mehr Argumente als Platzhalter")
	}
	return b.String(), nil
}

// Quote liefert einen maskierten String-Literal ('…').
func Quote(s string) string {
	var b strings.Builder
	writeString(&b, s)
	return b.String()
}

func writeValue(b *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("NULL")
	case string:
		writeString(b, x)
	case []byte:
		writeString(b, string(x))
	case bool:
		if x {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
	case int:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case int32:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case uint:
		b.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint64:
		b.WriteString(strconv.FormatUint(x, 10))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			b.WriteString("NULL")
		} else {
			b.WriteString(strconv.FormatFloat(x, 'f', -1, 64))
		}
	case float32:
		b.WriteString(strconv.FormatFloat(float64(x), 'f', -1, 32))
	case time.Time:
		if x.IsZero() {
			b.WriteString("NULL")
		} else {
			b.WriteString("'" + x.Format("2006-01-02 15:04:05") + "'")
		}
	case Raw:
		b.WriteString(string(x))
	default:
		return fmt.Errorf("mariadb: Typ %T nicht unterstützt", v)
	}
	return nil
}

// Raw wird unverändert eingesetzt (nur für selbst gebaute, sichere Ausdrücke).
type Raw string

func writeString(b *strings.Builder, s string) {
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case 0:
			b.WriteString(`\0`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '"':
			b.WriteString(`\"`)
		case 0x1a:
			b.WriteString(`\Z`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
}

// ── Protokoll ────────────────────────────────────────────────────────────────

const (
	capLongPassword   = 1
	capLongFlag       = 4
	capConnectWithDB  = 8
	capProtocol41     = 0x200
	capTransactions   = 0x2000
	capSecureConn     = 0x8000
	capMultiResults   = 0x20000
	capPluginAuth     = 0x80000
	statusMoreResults = 0x0008
	nativePlugin      = "mysql_native_password"
	charsetUTF8MB4    = 45 // utf8mb4_general_ci
	maxPayload        = 1<<24 - 1
)

type conn struct {
	nc      net.Conn
	r       *bufio.Reader
	seq     byte
	timeout time.Duration
	reused  bool
}

func dial(ctx context.Context, cfg Config) (*conn, error) {
	d := net.Dialer{Timeout: cfg.Timeout}
	nc, err := d.DialContext(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, err
	}
	c := &conn{nc: nc, r: bufio.NewReaderSize(nc, 64<<10), timeout: cfg.Timeout}
	c.deadline(ctx)
	if err := c.handshake(cfg); err != nil {
		nc.Close()
		return nil, err
	}
	return c, nil
}

func (c *conn) close() { _ = c.nc.Close() }

func (c *conn) deadline(ctx context.Context) {
	dl := time.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	_ = c.nc.SetDeadline(dl)
}

func (c *conn) readPacket() ([]byte, error) {
	var out []byte
	for {
		var h [4]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return nil, err
		}
		n := int(h[0]) | int(h[1])<<8 | int(h[2])<<16
		c.seq = h[3] + 1
		buf := make([]byte, n)
		if _, err := io.ReadFull(c.r, buf); err != nil {
			return nil, err
		}
		if out == nil && n < maxPayload {
			return buf, nil
		}
		out = append(out, buf...)
		if n < maxPayload {
			return out, nil
		}
	}
}

func (c *conn) writePacket(p []byte) error {
	for {
		n := len(p)
		if n > maxPayload {
			n = maxPayload
		}
		h := []byte{byte(n), byte(n >> 8), byte(n >> 16), c.seq}
		c.seq++
		if _, err := c.nc.Write(append(h, p[:n]...)); err != nil {
			return err
		}
		p = p[n:]
		if n < maxPayload {
			return nil
		}
	}
}

func parseErr(p []byte) error {
	e := &Error{}
	if len(p) >= 3 {
		e.Code = binary.LittleEndian.Uint16(p[1:3])
		rest := p[3:]
		if len(rest) >= 6 && rest[0] == '#' {
			e.State = string(rest[1:6])
			rest = rest[6:]
		}
		e.Msg = string(rest)
	}
	return e
}

// NativePassword berechnet die Antwort für mysql_native_password:
// SHA1(pw) XOR SHA1(scramble + SHA1(SHA1(pw))).
func NativePassword(scramble []byte, password string) []byte {
	if password == "" {
		return nil
	}
	h1 := sha1.Sum([]byte(password))
	h2 := sha1.Sum(h1[:])
	s := sha1.New()
	s.Write(scramble)
	s.Write(h2[:])
	h3 := s.Sum(nil)
	out := make([]byte, len(h1))
	for i := range h1 {
		out[i] = h1[i] ^ h3[i]
	}
	return out
}

func (c *conn) handshake(cfg Config) error {
	p, err := c.readPacket()
	if err != nil {
		return fmt.Errorf("mariadb: Begrüßung: %w", err)
	}
	if len(p) > 0 && p[0] == 0xff {
		return parseErr(p)
	}
	if len(p) < 1 || p[0] != 10 {
		return errors.New("mariadb: unbekanntes Protokoll")
	}
	pos := 1
	end := indexByte(p, pos, 0)
	if end < 0 {
		return errors.New("mariadb: Begrüßung kaputt")
	}
	pos = end + 1 + 4 // Server-Version, Verbindungs-ID
	if len(p) < pos+8+1+2 {
		return errors.New("mariadb: Begrüßung zu kurz")
	}
	scramble := append([]byte{}, p[pos:pos+8]...)
	pos += 8 + 1
	caps := uint32(binary.LittleEndian.Uint16(p[pos:]))
	pos += 2
	plugin := nativePlugin
	if len(p) >= pos+16 {
		pos += 1 + 2 // Zeichensatz, Status
		caps |= uint32(binary.LittleEndian.Uint16(p[pos:])) << 16
		pos += 2
		authLen := int(p[pos])
		pos += 1 + 10 // reserviert (bei MariaDB: 6 + 4 erweiterte Fähigkeiten)
		if caps&capSecureConn != 0 {
			n := authLen - 8
			if n < 13 {
				n = 13
			}
			if len(p) >= pos+n {
				part := p[pos : pos+n]
				if part[len(part)-1] == 0 {
					part = part[:len(part)-1]
				}
				scramble = append(scramble, part...)
				pos += n
			}
		}
		if caps&capPluginAuth != 0 && pos < len(p) {
			if e := indexByte(p, pos, 0); e >= 0 {
				plugin = string(p[pos:e])
			} else {
				plugin = string(p[pos:])
			}
		}
	}
	if caps&capProtocol41 == 0 {
		return errors.New("mariadb: Server zu alt (kein Protokoll 4.1)")
	}

	auth := NativePassword(scramble, cfg.Password)
	if plugin != nativePlugin {
		auth = nil // Server fordert dann per Auth-Switch das passende Verfahren an
	}
	flags := uint32(capLongPassword | capLongFlag | capProtocol41 | capTransactions | capSecureConn | capMultiResults | capPluginAuth)
	if cfg.Database != "" {
		flags |= capConnectWithDB
	}
	resp := make([]byte, 0, 128)
	resp = binary.LittleEndian.AppendUint32(resp, flags)
	resp = binary.LittleEndian.AppendUint32(resp, 1<<24)
	resp = append(resp, charsetUTF8MB4)
	resp = append(resp, make([]byte, 23)...)
	resp = append(resp, cfg.User...)
	resp = append(resp, 0)
	resp = append(resp, byte(len(auth)))
	resp = append(resp, auth...)
	if cfg.Database != "" {
		resp = append(resp, cfg.Database...)
		resp = append(resp, 0)
	}
	resp = append(resp, nativePlugin...)
	resp = append(resp, 0)
	if err := c.writePacket(resp); err != nil {
		return err
	}

	for i := 0; i < 3; i++ {
		p, err := c.readPacket()
		if err != nil {
			return fmt.Errorf("mariadb: Anmeldung: %w", err)
		}
		switch {
		case len(p) == 0:
			return errors.New("mariadb: leere Antwort bei der Anmeldung")
		case p[0] == 0x00:
			return nil
		case p[0] == 0xff:
			return parseErr(p)
		case p[0] == 0xfe: // Auth-Switch
			e := indexByte(p, 1, 0)
			if e < 0 {
				return errors.New("mariadb: Auth-Switch kaputt")
			}
			name := string(p[1:e])
			if name != nativePlugin {
				return fmt.Errorf("mariadb: Anmeldeverfahren %q wird nicht unterstützt – Benutzer mit mysql_native_password anlegen", name)
			}
			data := p[e+1:]
			if n := len(data); n > 0 && data[n-1] == 0 {
				data = data[:n-1]
			}
			if err := c.writePacket(NativePassword(data, cfg.Password)); err != nil {
				return err
			}
		default:
			return fmt.Errorf("mariadb: unerwartete Antwort 0x%02x bei der Anmeldung", p[0])
		}
	}
	return errors.New("mariadb: Anmeldung hängt")
}

func indexByte(p []byte, from int, b byte) int {
	for i := from; i < len(p); i++ {
		if p[i] == b {
			return i
		}
	}
	return -1
}

// lenenc liest eine Zahl mit variabler Länge. null=true bei 0xfb.
func lenenc(p []byte, pos int) (v uint64, n int, null bool, err error) {
	if pos >= len(p) {
		return 0, 0, false, io.ErrUnexpectedEOF
	}
	switch b := p[pos]; {
	case b < 0xfb:
		return uint64(b), 1, false, nil
	case b == 0xfb:
		return 0, 1, true, nil
	case b == 0xfc:
		if pos+3 > len(p) {
			return 0, 0, false, io.ErrUnexpectedEOF
		}
		return uint64(binary.LittleEndian.Uint16(p[pos+1:])), 3, false, nil
	case b == 0xfd:
		if pos+4 > len(p) {
			return 0, 0, false, io.ErrUnexpectedEOF
		}
		return uint64(p[pos+1]) | uint64(p[pos+2])<<8 | uint64(p[pos+3])<<16, 4, false, nil
	default:
		if pos+9 > len(p) {
			return 0, 0, false, io.ErrUnexpectedEOF
		}
		return binary.LittleEndian.Uint64(p[pos+1:]), 9, false, nil
	}
}

func lenencStr(p []byte, pos int) (s string, n int, null bool, err error) {
	l, k, null, err := lenenc(p, pos)
	if err != nil || null {
		return "", k, null, err
	}
	if pos+k+int(l) > len(p) {
		return "", 0, false, io.ErrUnexpectedEOF
	}
	return string(p[pos+k : pos+k+int(l)]), k + int(l), false, nil
}

func isEOF(p []byte) bool { return len(p) > 0 && p[0] == 0xfe && len(p) < 9 }

func (c *conn) query(ctx context.Context, q string) (Result, error) {
	c.deadline(ctx)
	defer func() { c.reused = true }()
	c.seq = 0
	if err := c.writePacket(append([]byte{0x03}, q...)); err != nil {
		return Result{}, err
	}
	var res Result
	for {
		more, err := c.readResult(&res)
		if err != nil || !more {
			return res, err
		}
	}
}

// readResult liest ein Ergebnis; more=true, wenn der Server weitere ankündigt.
func (c *conn) readResult(res *Result) (bool, error) {
	p, err := c.readPacket()
	if err != nil {
		return false, err
	}
	if len(p) == 0 {
		return false, errors.New("mariadb: leere Antwort")
	}
	switch p[0] {
	case 0x00:
		aff, n1, _, _ := lenenc(p, 1)
		id, n2, _, _ := lenenc(p, 1+n1)
		res.AffectedRows += int64(aff)
		res.LastInsertID = int64(id)
		st := 1 + n1 + n2
		if st+2 <= len(p) {
			return binary.LittleEndian.Uint16(p[st:])&statusMoreResults != 0, nil
		}
		return false, nil
	case 0xff:
		return false, parseErr(p)
	case 0xfb:
		return false, errors.New("mariadb: LOCAL INFILE nicht unterstützt")
	}
	ncol, _, _, err := lenenc(p, 0)
	if err != nil {
		return false, err
	}
	cols := make([]string, 0, ncol)
	for i := uint64(0); i < ncol; i++ {
		cp, err := c.readPacket()
		if err != nil {
			return false, err
		}
		pos := 0
		var name string
		for f := 0; f < 5; f++ { // catalog, schema, table, org_table, name
			s, n, _, err := lenencStr(cp, pos)
			if err != nil {
				return false, err
			}
			name = s
			pos += n
		}
		cols = append(cols, name)
	}
	if p, err := c.readPacket(); err != nil {
		return false, err
	} else if !isEOF(p) {
		return false, errors.New("mariadb: EOF nach Spalten fehlt")
	}
	res.Columns = cols
	for {
		p, err := c.readPacket()
		if err != nil {
			return false, err
		}
		if p[0] == 0xff {
			return false, parseErr(p)
		}
		if isEOF(p) {
			more := len(p) >= 5 && binary.LittleEndian.Uint16(p[3:])&statusMoreResults != 0
			return more, nil
		}
		row := make(Row, ncol)
		pos := 0
		for i := range row {
			s, n, null, err := lenencStr(p, pos)
			if err != nil {
				return false, err
			}
			row[i] = Field{V: s, Null: null}
			pos += n
		}
		res.Rows = append(res.Rows, row)
	}
}
