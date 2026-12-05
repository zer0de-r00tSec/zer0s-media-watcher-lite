package mariadb

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestInterpolate(t *testing.T) {
	q, err := Interpolate("INSERT INTO t VALUES (?,?,?,?,?)", "O'Neil \\ \"x\"\n", 42, nil, 7.5, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `INSERT INTO t VALUES ('O\'Neil \\ \"x\"\n',42,NULL,7.5,1)`
	if q != want {
		t.Fatalf("got  %s\nwant %s", q, want)
	}
	if _, err := Interpolate("SELECT ?", 1, 2); err == nil {
		t.Fatal("zu viele Argumente nicht erkannt")
	}
	if _, err := Interpolate("SELECT ?, ?", 1); err == nil {
		t.Fatal("zu wenige Argumente nicht erkannt")
	}
	if _, err := Interpolate("SELECT ?", struct{}{}); err == nil {
		t.Fatal("unbekannter Typ nicht erkannt")
	}
}

// ── Test-Server ──────────────────────────────────────────────────────────────

type fakeServer struct {
	ln       net.Listener
	password string
	switchTo bool // Auth-Switch erzwingen
	mu       sync.Mutex
	queries  []string
}

func newFake(t *testing.T, password string, switchTo bool) *fakeServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{ln: ln, password: password, switchTo: switchTo}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeServer) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

type pk struct {
	r   *bufio.Reader
	w   net.Conn
	seq byte
}

func (p *pk) read() ([]byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(p.r, h[:]); err != nil {
		return nil, err
	}
	n := int(h[0]) | int(h[1])<<8 | int(h[2])<<16
	p.seq = h[3] + 1
	b := make([]byte, n)
	_, err := io.ReadFull(p.r, b)
	return b, err
}

func (p *pk) write(b []byte) {
	n := len(b)
	p.w.Write(append([]byte{byte(n), byte(n >> 8), byte(n >> 16), p.seq}, b...))
	p.seq++
}

func lenencBytes(s string) []byte {
	if len(s) < 251 {
		return append([]byte{byte(len(s))}, s...)
	}
	b := []byte{0xfc, byte(len(s)), byte(len(s) >> 8)}
	return append(b, s...)
}

func checkAuth(scramble, token []byte, pw string) bool {
	if pw == "" {
		return len(token) == 0
	}
	h1 := sha1.Sum([]byte(pw))
	stored := sha1.Sum(h1[:])
	s := sha1.New()
	s.Write(scramble)
	s.Write(stored[:])
	x := s.Sum(nil)
	for i := range x {
		x[i] ^= token[i]
	}
	got := sha1.Sum(x)
	return bytes.Equal(got[:], stored[:])
}

func (f *fakeServer) serve(c net.Conn) {
	defer c.Close()
	p := &pk{r: bufio.NewReader(c), w: c}
	scramble := []byte("abcdefgh123456789012")
	hs := []byte{10}
	hs = append(hs, "10.11.6-MariaDB\x00"...)
	hs = binary.LittleEndian.AppendUint32(hs, 7)
	hs = append(hs, scramble[:8]...)
	hs = append(hs, 0)
	caps := uint32(capLongPassword | capProtocol41 | capSecureConn | capPluginAuth | capConnectWithDB)
	hs = binary.LittleEndian.AppendUint16(hs, uint16(caps))
	hs = append(hs, 45, 2, 0)
	hs = binary.LittleEndian.AppendUint16(hs, uint16(caps>>16))
	hs = append(hs, 21)
	hs = append(hs, make([]byte, 10)...)
	hs = append(hs, scramble[8:]...)
	hs = append(hs, 0)
	hs = append(hs, "mysql_native_password\x00"...)
	p.write(hs)

	resp, err := p.read()
	if err != nil {
		return
	}
	pos := 4 + 4 + 1 + 23
	e := bytes.IndexByte(resp[pos:], 0)
	pos += e + 1
	l := int(resp[pos])
	token := resp[pos+1 : pos+1+l]
	sc := scramble
	if f.switchTo {
		sc = []byte("ZYXWVUTSRQPONMLKJIHG")
		p.write(append(append([]byte{0xfe}, "mysql_native_password\x00"...), append(sc, 0)...))
		token, err = p.read()
		if err != nil {
			return
		}
	}
	if !checkAuth(sc, token, f.password) {
		p.write(append([]byte{0xff, 0x15, 0x04, '#'}, "28000Access denied"...))
		return
	}
	p.write([]byte{0, 0, 0, 2, 0, 0, 0})

	for {
		pk2, err := p.read()
		if err != nil {
			return
		}
		if pk2[0] != 0x03 {
			return
		}
		q := string(pk2[1:])
		f.mu.Lock()
		f.queries = append(f.queries, q)
		f.mu.Unlock()
		switch {
		case strings.HasPrefix(q, "SELECT"):
			p.write([]byte{2})
			for _, name := range []string{"id", "name"} {
				col := []byte{}
				for _, s := range []string{"def", "db", "t", "t", name, name} {
					col = append(col, lenencBytes(s)...)
				}
				col = append(col, 0x0c, 45, 0, 0, 0, 0, 0, 253, 0, 0, 0, 0, 0)
				p.write(col)
			}
			p.write([]byte{0xfe, 0, 0, 2, 0})
			p.write(append(lenencBytes("1"), lenencBytes("Der Pate")...))
			p.write(append(lenencBytes("2"), 0xfb))
			long := strings.Repeat("x", 300)
			p.write(append(lenencBytes("3"), lenencBytes(long)...))
			p.write([]byte{0xfe, 0, 0, 2, 0})
		case strings.HasPrefix(q, "BAD"):
			p.write(append([]byte{0xff, 0x28, 0x04, '#'}, "42000Syntax error"...))
		case strings.HasPrefix(q, "KILL"):
			return // Verbindung "vom Server getrennt"
		default:
			p.write([]byte{0, 3, 9, 2, 0, 0, 0})
		}
	}
}

func TestClient(t *testing.T) {
	for _, sw := range []bool{false, true} {
		f := newFake(t, "geheim", sw)
		db := Open(Config{Host: "127.0.0.1", Port: f.port(), User: "mw", Password: "geheim", Database: "mw", Timeout: 5 * time.Second})
		ctx := context.Background()
		res, err := db.Query(ctx, "SELECT id, name FROM t WHERE x = ?", "a'b")
		if err != nil {
			t.Fatalf("switch=%v: %v", sw, err)
		}
		if strings.Join(res.Columns, ",") != "id,name" || len(res.Rows) != 3 {
			t.Fatalf("Ergebnis: %+v", res)
		}
		if res.Rows[0].Int(0) != 1 || res.Rows[0].Str(1) != "Der Pate" || !res.Rows[1][1].Null || len(res.Rows[2].Str(1)) != 300 {
			t.Fatalf("Zeilen: %+v", res.Rows)
		}
		r, err := db.Exec(ctx, "INSERT INTO t VALUES (?)", 1)
		if err != nil || r.AffectedRows != 3 || r.LastInsertID != 9 {
			t.Fatalf("Exec: %+v %v", r, err)
		}
		_, err = db.Exec(ctx, "BAD")
		var se *Error
		if !errors.As(err, &se) || se.Code != 0x428 || se.State != "42000" {
			t.Fatalf("Fehler: %v", err)
		}
		// Server trennt eine Verbindung aus dem Pool: nächste Abfrage verbindet neu
		_, _ = db.Exec(ctx, "KILL")
		if _, err := db.Query(ctx, "SELECT 1"); err != nil {
			t.Fatalf("nach Trennung: %v", err)
		}
		db.Close()
	}
}

func TestFalschesPasswort(t *testing.T) {
	f := newFake(t, "geheim", false)
	db := Open(Config{Host: "127.0.0.1", Port: f.port(), User: "mw", Password: "falsch", Timeout: 5 * time.Second})
	_, err := db.Query(context.Background(), "SELECT 1")
	var se *Error
	if !errors.As(err, &se) || se.Code != 1045 {
		t.Fatalf("erwartet Access denied, bekam %v", err)
	}
}
