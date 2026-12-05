# media-watcher-lite @VERSION@ – Installationspaket

## Inhalt

| Pfad | |
|------|---|
| `install.sh` | Installer: Neuinstallation, später Menü (Module, Einstellungen, Update, Status, Deinstallation) |
| `bin/` | fertig gebautes Programm für amd64 und arm64 (kein Go nötig) |
| `docker/` | Dockerfiles: `slim` (ohne Verarbeitung) und `full` (mit FileBot, ffmpeg, unrar) |
| `src/` | kompletter Quellcode inkl. Handbuch in `src/docs/HANDBUCH.md` |

## Module

Die Weboberfläche ist immer dabei. Alles andere wählst du bei der Installation:

| Modul | Was |
|-------|-----|
| **download** | FTPS-Download von der Site (glftpd), Filter in FTPRush-Syntax, SFV-Prüfung, Retry aus dem Archiv |
| **irc** | [NEU]/[KOMPLETT]-Announces als Auslöser, auch FiSH (braucht download) |
| **process** | Entpacken, Forced-Subs, x265, FileBot, ins LAN verschieben |
| **library** | Bestand in MariaDB: IMDb-Rating/Genre, Plex-Abgleich, Dupe-Regeln |
| **telegram** | Benachrichtigungen |

Ohne **process** ist es ein reiner Downloader: Nach 100 % SFV wandert der Release in den
Fertig-Ordner (optional). Dafür reicht das kleine Image bzw. das Programm allein.

## Neu in 2.1.0

**Regeln je Section** (Einstellungen → Bestand → *Regeln je Section*): Jede Section – egal wie viele – hat einen
Modus (*globale Regeln*, *eigene Regeln*, *ohne Prüfung*) und eine Art (*automatisch*, *Film*, *Film 4K*, *Serie*,
*Doku*). Eigene Regeln heißt: eigene Genres (erlaubt/ausgeschlossen), Mindest-Rating, Stimmen, Serien-Liste und
S01-Zwang. *Film 4K* zählt alles der Section zur 4K-Sammlung, auch ohne `2160p` im Namen. Der Filtertest zeigt
pro Section, welche Regeln greifen. Bestehende Konfigurationen laufen unverändert weiter (alles global).
Update: `install.sh` erneut aufrufen → *Update*. Details in `src/docs/HANDBUCH.md`.

## Installieren

```bash
unzip media-watcher-lite-@VERSION@.zip
cd media-watcher-lite-@VERSION@
sudo ./install.sh
```

Der Installer fragt nacheinander:

1. **Betriebsart:** Docker (auch Unraid) oder nativ mit systemd (Debian/Ubuntu). Bei nur einer Möglichkeit fragt er nicht.
2. **Pfade:** appdata bzw. Konfiguration, Download-Share, PUID/PGID, Zeitzone, Port.
3. **Module** (j/n je Modul).
4. **Weboberfläche:** Benutzer und Passwort.
5. **Je Modul die Werte:** Site-Zugang und Sections mit Filtern, IRC/BNC/FiSH, Ziele und Encoding plus FileBot-Lizenz, MariaDB/Plex/OMDb, Telegram.
6. **Dry-Run** für den ersten Lauf (empfohlen).

Danach:

- **Docker:** Er baut das Image lokal (`media-watcher-lite:@VERSION@-slim` oder `-full`). Wenn du eine neue MariaDB wählst, startet er sie als Container `<name>-mariadb` mit eigenem Netz. Danach startet er den Container.
- **Nativ:** Er installiert per apt, was das Modul process braucht: ffmpeg, unrar und FileBot über das offizielle FileBot-Repository. Bei einer neuen MariaDB kommt `mariadb-server` dazu. Dann richtet er den Benutzer und `media-watcher-lite.service` ein.

Passwörter und Tokens landen **nie** in `config.json`. Sie stehen in einer Env-Datei, die nur root lesen darf:

- Docker: `<appdata>/install/`
- Nativ: `/etc/media-watcher-lite/`

## Später: Module nachrüsten, ändern, aktualisieren

Einfach erneut `sudo ./install.sh` starten. Der Installer findet die Installation und zeigt das Menü:

- **Module hinzufügen/entfernen:** Er fragt nur die neuen Module ab und installiert, was fehlt. Bei Docker baut er auf das `full`-Image um und hängt `/dest` ein.
- **Einstellungen eines Moduls neu abfragen**
- **Aktualisieren:** neues Programm bzw. Image, Einstellungen bleiben
- **Status anzeigen**
- **Deinstallieren:** Konfiguration und Downloads bleiben, wenn du willst

Liegt die Installation an einem anderen Ort: `sudo ./install.sh --dir <appdata>/install`.

## Umstieg vom bisherigen Unraid-Container

Der Installer bemerkt `/mnt/user/appdata/media-watcher/config.json` und übernimmt sie auf Wunsch,
zusammen mit Status, Download-Liste und FileBot-Lizenz. Die Module liest er aus deinen Schaltern.
Danach bietet er an, den alten Container `media-watcher` zu stoppen. Er löscht ihn nicht.
Die Werte aus dem Unraid-Template (`MW_FTP_*`, `MW_DB_*` …) fragt er neu ab.

## Ohne Installer

Das Programm braucht nur `config.json` und die `MW_*`-Variablen:

```bash
bin/media-watcher-linux-amd64 config -config ./config.json init
bin/media-watcher-linux-amd64 config -config ./config.json set process.enabled:=false done_root=/srv/fertig
MW_FTP_HOST=… MW_FTP_USER=… MW_FTP_PASS=… bin/media-watcher-linux-amd64 -config ./config.json
```

Alle Optionen stehen in `src/docs/HANDBUCH.md`.
