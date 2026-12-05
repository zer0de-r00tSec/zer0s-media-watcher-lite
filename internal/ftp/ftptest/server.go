// Package ftptest ist ein minimaler FTP/FTPS-Server für Tests (glftpd-ähnlich).
package ftptest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Server struct {
	Root     string // lokales Verzeichnis als Site-Inhalt
	User     string
	Password string
	TLS      bool
	ln       net.Listener
	tlsCfg   *tls.Config
	wg       sync.WaitGroup
	// Zähler für Tests
	Logins atomic.Int64
	Retrs  atomic.Int64
	// NoRetrieve: Dateinamen, deren RETR mit 553 abgelehnt wird (glftpd noretrieve)
	NoRetrieve []string
	// DenyRetr: Dateinamen, deren RETR mit "553 Permission denied." abgelehnt wird
	DenyRetr []string
	// MaxSimRetr: höchstens so viele gleichzeitige RETR, darüber 553 (glftpd max_sim_down)
	MaxSimRetr int32
	activeRetr atomic.Int32
	// BusyHits zählt die abgelehnten RETR
	BusyHits atomic.Int64
	// RetrDelay: jede Übertragung dauert mindestens so lange (für Parallelitäts-Tests)
	RetrDelay time.Duration
	// FailRetr: Dateiname, dessen erster RETR nach N Bytes abbricht
	FailRetr  string
	FailAfter int64
	failed    atomic.Bool
}

func (s *Server) Start() (string, error) {
	if s.TLS {
		cert, err := selfSigned()
		if err != nil {
			return "", err
		}
		s.tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, ClientSessionCache: nil}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.ln = ln
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() { defer s.wg.Done(); s.handle(c) }()
		}
	}()
	return ln.Addr().String(), nil
}

func (s *Server) Close() { s.ln.Close() }

type session struct {
	conn   net.Conn
	rw     *bufio.ReadWriter
	prot   bool
	pasv   net.Listener
	rest   int64
	authed bool
	cwd    string
}

func (se *session) reply(code int, msg string) {
	fmt.Fprintf(se.rw, "%d %s\r\n", code, msg)
	se.rw.Flush()
}

func (s *Server) handle(c net.Conn) {
	se := &session{conn: c, rw: bufio.NewReadWriter(bufio.NewReader(c), bufio.NewWriter(c))}
	defer func() { se.conn.Close() }()
	fmt.Fprintf(se.rw, "220-glFTPd test\r\n220 ready\r\n")
	se.rw.Flush()
	user := ""
	for {
		line, err := se.rw.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd, arg, _ := strings.Cut(line, " ")
		cmd = strings.ToUpper(cmd)
		if !se.authed && cmd != "AUTH" && cmd != "USER" && cmd != "PASS" && cmd != "QUIT" {
			se.reply(530, "Please login")
			continue
		}
		switch cmd {
		case "AUTH":
			if !s.TLS {
				se.reply(502, "no tls")
				continue
			}
			se.reply(234, "AUTH TLS successful")
			tc := tls.Server(se.conn, s.tlsCfg)
			if err := tc.Handshake(); err != nil {
				return
			}
			se.conn = tc
			se.rw = bufio.NewReadWriter(bufio.NewReader(tc), bufio.NewWriter(tc))
		case "USER":
			user = arg
			se.reply(331, "Password required")
		case "PASS":
			if user == s.User && arg == s.Password {
				se.authed = true
				s.Logins.Add(1)
				se.reply(230, "User logged in")
			} else {
				se.reply(530, "Login incorrect")
			}
		case "PBSZ":
			se.reply(200, "PBSZ 0")
		case "PROT":
			se.prot = strings.EqualFold(arg, "P")
			se.reply(200, "Protection set")
		case "TYPE":
			se.reply(200, "Type set to I")
		case "SITE":
			se.reply(200, "SITE "+arg+" ok")
		case "NOOP":
			se.reply(200, "NOOP ok")
		case "PASV":
			if se.pasv != nil {
				se.pasv.Close()
			}
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				se.reply(425, "no pasv")
				continue
			}
			se.pasv = l
			p := l.Addr().(*net.TCPAddr).Port
			se.reply(227, fmt.Sprintf("Entering Passive Mode (127,0,0,1,%d,%d)", p/256, p%256))
		case "REST":
			se.rest, _ = strconv.ParseInt(arg, 10, 64)
			se.reply(350, "Restarting")
		case "SIZE":
			fi, err := os.Stat(s.local(arg))
			if err != nil {
				se.reply(550, "No such file")
				continue
			}
			se.reply(213, strconv.FormatInt(fi.Size(), 10))
		case "CWD":
			p := arg
			if !strings.HasPrefix(p, "/") {
				p = path.Join("/"+se.cwd, p)
			}
			if fi, err := os.Stat(s.local(p)); err != nil || !fi.IsDir() {
				se.reply(550, p+"/: No such file or directory.")
				continue
			}
			se.cwd = path.Clean(p)
			se.reply(250, "CWD command successful.")
		case "LIST":
			p := strings.TrimSpace(strings.TrimPrefix(arg, "-a"))
			if p == "" {
				p = "/" + se.cwd
			}
			entries, err := os.ReadDir(s.local(p))
			if err != nil {
				// wie glftpd: LIST auf einen fehlenden Pfad liefert eine leere Liste, keinen Fehler
				s.transfer(se, func(w io.Writer) { fmt.Fprintf(w, "total 0\r\n") })
				continue
			}
			s.transfer(se, func(w io.Writer) {
				names := []string{}
				for _, e := range entries {
					names = append(names, e.Name())
				}
				sort.Strings(names)
				fmt.Fprintf(w, "total 0\r\n")
				for _, e := range entries {
					fi, _ := e.Info()
					t := "-"
					if e.IsDir() {
						t = "d"
					}
					fmt.Fprintf(w, "%srwxrwxrwx   1 user     group    %10d %s %s\r\n", t, fi.Size(),
						fi.ModTime().Format("Jan _2 15:04"), e.Name())
				}
			})
		case "RETR":
			blocked := false
			for _, n := range s.NoRetrieve {
				if path.Base(arg) == n {
					blocked = true
				}
			}
			if blocked {
				se.reply(553, path.Base(arg)+" is marked unretrievable.")
				continue
			}
			denied := false
			for _, n := range s.DenyRetr {
				if path.Base(arg) == n {
					denied = true
				}
			}
			if denied {
				se.reply(553, "Permission denied.")
				continue
			}
			if s.MaxSimRetr > 0 && s.activeRetr.Add(1) > s.MaxSimRetr {
				s.activeRetr.Add(-1)
				s.BusyHits.Add(1)
				se.reply(553, "You have reached your maximum simultaneous downloads allowed.")
				continue
			}
			release := func() {
				if s.MaxSimRetr > 0 {
					s.activeRetr.Add(-1)
				}
			}
			f, err := os.Open(s.local(arg))
			if err != nil {
				release()
				se.reply(550, "No such file")
				continue
			}
			s.Retrs.Add(1)
			off := se.rest
			se.rest = 0
			fail := s.FailRetr != "" && path.Base(arg) == s.FailRetr && s.failed.CompareAndSwap(false, true)
			s.transfer(se, func(w io.Writer) {
				f.Seek(off, io.SeekStart)
				if fail {
					io.CopyN(w, f, s.FailAfter)
					return
				}
				io.Copy(w, f)
				time.Sleep(s.RetrDelay)
			})
			f.Close()
			release()
			if fail {
				// Abbruch simulieren: Kontrollverbindung schließen
				se.conn.Close()
				return
			}
		case "QUIT":
			se.reply(221, "Bye")
			return
		default:
			se.reply(502, "not implemented")
		}
	}
}

func (s *Server) transfer(se *session, write func(io.Writer)) {
	if se.pasv == nil {
		se.reply(425, "Use PASV first")
		return
	}
	se.pasv.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	dc, err := se.pasv.Accept()
	se.pasv.Close()
	se.pasv = nil
	if err != nil {
		se.reply(425, "no data connection")
		return
	}
	se.reply(150, "Opening BINARY mode data connection")
	var conn net.Conn = dc
	if se.prot {
		tc := tls.Server(dc, s.tlsCfg)
		if err := tc.Handshake(); err != nil {
			dc.Close()
			se.reply(522, "TLS on data failed")
			return
		}
		conn = tc
	}
	write(conn)
	conn.Close()
	se.reply(226, "Transfer complete")
}

func (s *Server) local(p string) string {
	clean := path.Clean("/" + p)
	return filepath.Join(s.Root, filepath.FromSlash(clean))
}

func selfSigned() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "glftpd"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{"glftpd"}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// HoldRetrSlot belegt einen Download-Slot für d – wie eine andere Sitzung desselben Users.
func (s *Server) HoldRetrSlot(d time.Duration) {
	s.activeRetr.Add(1)
	time.AfterFunc(d, func() { s.activeRetr.Add(-1) })
}
