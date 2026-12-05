package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"media-watcher/internal/config"
	"media-watcher/internal/fetch"
)

// configCmd: Konfiguration ohne Weboberfläche bearbeiten (wird von install.sh benutzt).
//
//	media-watcher config [-config pfad] init                 Standard anlegen (Dry-Run), falls fehlt
//	media-watcher config [-config pfad] set a.b=text c:=json Werte setzen (text = String, := = JSON)
//	media-watcher config [-config pfad] get a.b              Wert als JSON ausgeben
//	media-watcher config [-config pfad] check                prüfen (mit Umgebungsvariablen)
//
// Pfade mit Punkten, Listen mit Index: ftp.sections.0.filters
// Passwörter/Tokens werden nie gespeichert – die kommen aus MW_*-Variablen.
func configCmd(args []string) int {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	path := fs.String("config", envOr("MW_CONFIG", "/config/config.json"), "Pfad zur Konfiguration")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "Aufruf: media-watcher config [-config pfad] init | set k=v … | get k | check")
		return 2
	}
	switch rest[0] {
	case "init":
		if _, err := os.Stat(*path); err == nil {
			return 0
		}
		c := config.Default()
		c.DryRun = true
		if err := config.Save(*path, c); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "set":
		if err := configSet(*path, rest[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "get":
		if len(rest) != 2 {
			fmt.Fprintln(os.Stderr, "get braucht genau einen Schlüssel")
			return 2
		}
		m, err := configMap(*path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		v, err := lookup(m, rest[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if s, ok := v.(string); ok {
			fmt.Println(s)
			return 0
		}
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
		return 0
	case "check":
		cfg, err := config.Load(*path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := fetch.CheckFilters(cfg); err != nil {
			fmt.Fprintln(os.Stderr, "Filter:", err)
			return 1
		}
		for _, w := range cfg.Warnings {
			fmt.Println("Hinweis:", w)
		}
		fmt.Println("Konfiguration OK")
		return 0
	}
	fmt.Fprintln(os.Stderr, "unbekannt:", rest[0])
	return 2
}

// configMap: Defaults + Datei als generische Map.
func configMap(path string) (map[string]any, error) {
	c, err := config.LoadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

func configSet(path string, pairs []string) error {
	m, err := configMap(path)
	if err != nil {
		return err
	}
	for _, p := range pairs {
		var key string
		var val any
		if i := strings.Index(p, ":="); i > 0 && (strings.Index(p, "=") == i+1) {
			key = p[:i]
			if err := json.Unmarshal([]byte(p[i+2:]), &val); err != nil {
				return fmt.Errorf("%s: kein gültiges JSON: %w", key, err)
			}
		} else if i := strings.Index(p, "="); i > 0 {
			key, val = p[:i], p[i+1:]
		} else {
			return fmt.Errorf("%q: erwartet schlüssel=wert oder schlüssel:=json", p)
		}
		if err := assign(m, strings.Split(key, "."), val); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c := config.Default()
	c.FTP.Sections = nil
	if err := json.Unmarshal(b, c); err != nil {
		return fmt.Errorf("Typ passt nicht: %w", err)
	}
	return config.Save(path, c)
}

func assign(cur any, keys []string, val any) error {
	for i, k := range keys {
		last := i == len(keys)-1
		switch node := cur.(type) {
		case map[string]any:
			if last {
				node[k] = val
				return nil
			}
			next, ok := node[k]
			if !ok || next == nil {
				if _, err := strconv.Atoi(keys[i+1]); err == nil {
					next = []any{}
				} else {
					next = map[string]any{}
				}
				node[k] = next
			}
			// Listen müssen beim Anhängen im Elternobjekt ersetzt werden
			if arr, ok := next.([]any); ok {
				idx, err := strconv.Atoi(keys[i+1])
				if err != nil {
					return fmt.Errorf("%s ist eine Liste, Index erwartet", k)
				}
				for len(arr) <= idx {
					arr = append(arr, map[string]any{})
				}
				node[k] = arr
				if i+1 == len(keys)-1 {
					arr[idx] = val
					return nil
				}
				return assign(arr[idx], keys[i+2:], val)
			}
			cur = next
		default:
			return fmt.Errorf("%s ist kein Objekt", strings.Join(keys[:i], "."))
		}
	}
	return nil
}

func lookup(cur any, key string) (any, error) {
	for _, k := range strings.Split(key, ".") {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[k]
			if !ok {
				return nil, fmt.Errorf("%s: nicht vorhanden", key)
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(node) {
				return nil, fmt.Errorf("%s: Index %s ungültig", key, k)
			}
			cur = node[i]
		default:
			return nil, fmt.Errorf("%s: nicht vorhanden", key)
		}
	}
	return cur, nil
}
