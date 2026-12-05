package irc

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

const rel = "Tierische.Superhelden.S02E04.Meister.der.Tarnung.GERMAN.DOKU.720P.WebHD.H264-Goodboy"

func TestParseUserLines(t *testing.T) {
	p, err := NewParser("", "", []string{"[BOT]"})
	if err != nil {
		t.Fatal(err)
	}
	lines := []struct {
		from, text, typ string
	}{
		{"[BOT]", "[NEU] :: [DOKU-DE-720p] :: [" + rel + "] von USER", "new"},
		{"[Pre]", "[TiMeOK] :: [DOKU-DE-720p] :: [" + rel + "] 1s after pre.", ""},
		{"[BOT]", "[RACE] :: [DOKU-DE-720p] :: USER steigt bei " + rel + " ein @ 54.71MB/s.", ""},
		{"[BOT]", "\x02[KOMPLETT]\x02 :: \x0304[DOKU-DE-720p]\x03 :: [" + rel + "] 17F - 771MB hochgeladen in 11.300s 68.22MB/s von 5 Racern. ", "complete"},
		{"someone", "[KOMPLETT] :: [DOKU-DE-720p] :: [" + rel + "] fake", ""},
		{".[BOT]", "[NEU] :: [DOKU-DE-720p] :: [" + rel + "] von USER", "new"}, // ZNC crypt NickPrefix
		{"*[BOT]", "[NEU] :: [DOKU-DE-720p] :: [" + rel + "] von USER", "new"},
	}
	for _, l := range lines {
		ev, ok := p.Parse(l.from, l.text)
		if l.typ == "" {
			if ok {
				t.Errorf("sollte ignoriert werden: %q -> %+v", l.text, ev)
			}
			continue
		}
		if !ok || ev.Type != l.typ || ev.Section != "DOKU-DE-720p" || ev.Release != rel {
			t.Errorf("%q -> %+v %v", l.text, ev, ok)
		}
	}
}

func TestClientJoinsAndDelivers(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	got := make(chan string, 4)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "USER"):
				fmt.Fprintf(c, ":srv 001 mwbot :Welcome\r\nPING :abc\r\n")
			case strings.HasPrefix(line, "PONG"):
				got <- line
			case strings.HasPrefix(line, "JOIN #ann key"):
				fmt.Fprintf(c, ":mwbot!u@h JOIN #ann\r\n")
				fmt.Fprintf(c, ":[BOT]!b@h PRIVMSG #ann :[KOMPLETT] :: [DOKU-DE-720p] :: [%s] 17F\r\n", rel)
			}
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	msgs := make(chan string, 1)
	cl := New(Config{Server: "127.0.0.1", Port: p, Nick: "mwbot", Channels: []Channel{{Name: "#ann", Key: "key"}}},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(ch, from, text string) { msgs <- from + "|" + text }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cl.Run(ctx)
	select {
	case m := <-msgs:
		if !strings.HasPrefix(m, "[BOT]|[KOMPLETT]") {
			t.Fatal(m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("keine Nachricht")
	}
	if s := cl.Status(); !s.Connected || len(s.Joined) != 1 {
		t.Fatalf("%+v", s)
	}
	if pong := <-got; pong != "PONG :abc" {
		t.Fatal(pong)
	}
}

// BNC: anderer Nick, Channels werden nachgespielt, mehr Channels als konfiguriert.
func TestClientBNC(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	joins := make(chan string, 4)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "JOIN") {
				joins <- line
			}
			if strings.HasPrefix(line, "USER") {
				fmt.Fprintf(c, ":znc 001 user :Welcome to ZNC\r\n")
				for _, ch := range []string{"#a", "#Ann", "#b", "#c", "#d"} {
					fmt.Fprintf(c, ":user!z@h JOIN :%s\r\n:znc 366 user %s :End of /NAMES list.\r\n", ch, ch)
				}
				fmt.Fprintf(c, ":[BOT]!b@h PRIVMSG #b :[KOMPLETT] :: [X] :: [Wrong.Chan-GRP] 1F\r\n")
				fmt.Fprintf(c, ":[BOT]!b@h PRIVMSG #ann :[KOMPLETT] :: [DOKU-DE-720p] :: [%s] 17F\r\n", rel)
			}
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	msgs := make(chan string, 4)
	cl := New(Config{Server: "127.0.0.1", Port: p, Nick: "mwbot", Channels: []Channel{{Name: "#ann"}}},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(ch, from, text string) { msgs <- ch }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cl.Run(ctx)
	select {
	case ch := <-msgs:
		if ch != "#ann" {
			t.Fatalf("Nachricht aus falschem Channel: %s", ch)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("keine Nachricht")
	}
	time.Sleep(2500 * time.Millisecond)
	if st := cl.Status(); !st.Connected || len(st.Joined) != 1 || st.Joined[0] != "#ann" {
		t.Fatalf("Status: %+v", st)
	}
	select {
	case j := <-joins:
		t.Fatalf("BNC ist schon im Channel, JOIN unnötig: %s", j)
	default:
	}
	select {
	case ch := <-msgs:
		t.Fatalf("zweite Nachricht aus %s", ch)
	default:
	}
}

func TestFish(t *testing.T) {
	line := "[KOMPLETT] :: [DOKU-DE-720p] :: [" + rel + "] 17F"
	enc := FishEncryptECB("geheim", line)
	if got, err := FishDecrypt("geheim", enc); err != nil || got != line {
		t.Fatalf("ECB: %q %v", got, err)
	}
	if _, err := FishDecrypt("falsch", enc); err == nil {
		t.Fatal("falscher Key sollte erkannt werden")
	}
	cbc := FishEncryptCBC("geheim", line, []byte("12345678"))
	if got, err := FishDecrypt("cbc:geheim", cbc); err != nil || got != line {
		t.Fatalf("CBC: %q %v", got, err)
	}
	// bekannter Vektor aus mIRC-FiSH: Key "test", Text "hello"
	if got, _ := FishDecrypt("test", FishEncryptECB("test", "hello")); got != "hello" {
		t.Fatal(got)
	}
}
