// devsite startet eine lokale FTPS-Test-Site (glftpd-ähnlich) zum Ausprobieren:
//
//	go run ./tools/devsite -root ./site -user test -pass test
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"

	"media-watcher/internal/ftp/ftptest"
)

func main() {
	root := flag.String("root", "./site", "Verzeichnis mit Site-Inhalt")
	user := flag.String("user", "test", "Benutzer")
	pass := flag.String("pass", "test", "Passwort")
	flag.Parse()
	srv := &ftptest.Server{Root: *root, User: *user, Password: *pass, TLS: true}
	addr, err := srv.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("FTPS (AUTH TLS) auf", addr)
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	<-c
	srv.Close()
}
