# media-watcher-lite

[![Build](https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/actions/workflows/docker.yml/badge.svg)](https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/actions/workflows/docker.yml)
[![Release](https://img.shields.io/github/v/release/zer0de-r00tSec/zer0s-media-watcher-lite)](https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/releases/latest)

Die modulare Ausgabe von [media-watcher](https://github.com/zer0de-r00tSec/zer0-media-watcher-full) – jeder Teil als Modul, mit Installer für Docker (auch Unraid) und systemd.

**Kurz gesagt: dein Autopilot für Releases.** Er lädt neue Releases von deiner FTP-Site, prüft sie, packt sie aus,
macht sie auf Wunsch kleiner und schiebt sie fertig benannt in deine Plex-Bibliothek.
Du schaust nur noch zu. Oder schläfst. :D

> 🇬🇧 *Tool for glftpd sites → Plex: download, verify, unpack, encode, rename, move. Docs are in German.*

---

## Inhalt

1. [Was macht das Ding?](#1-was-macht-das-ding)
2. [Was brauche ich?](#2-was-brauche-ich)
3. [Installieren](#3-installieren)
4. [Was fragt der Installer?](#4-was-fragt-der-installer)
5. [Die ersten Schritte danach](#5-die-ersten-schritte-danach)
6. [Filter für Einsteiger](#6-filter-für-einsteiger)
7. [Regeln je Section (Film, 4K, Serie, Doku …)](#7-regeln-je-section)
8. [Updaten, Module nachrüsten, Deinstallieren](#8-updaten-module-nachrüsten-deinstallieren)
9. [Hilfe, es geht nicht!](#9-hilfe-es-geht-nicht)
10. [Sicherheit](#10-sicherheit)
11. [Für Entwickler](#11-für-entwickler)

Alles bis ins letzte Detail steht im **[Handbuch](docs/HANDBUCH.md)**.

---

## 1. Was macht das Ding?

```
 deine FTP-Site            dein Server (hier läuft der Watcher)                  dein Plex
 ─────────────             ─────────────────────────────────────                 ─────────
 neuer Release   ──▶  ① laden  ② prüfen (SFV)  ③ entpacken  ④ x265  ⑤ umbenennen  ──▶  Filme/
 im IRC gemeldet                                                    (FileBot)          Serien/
```

1. **Laden:** Ein neuer Release taucht auf, per IRC-Ansage oder weil der Watcher regelmäßig nachschaut.
   Passt er zu deinen Filtern, wird er per FTPS geladen.
2. **Prüfen:** Jede Datei wird mit der SFV verglichen. Kaputtes wird neu geladen, bis alles 100 % ist.
3. **Entpacken:** RARs auspacken, Müll (Sample, Proof, NFO …) wegräumen, deutsche Forced-Untertitel behalten.
4. **Encodieren (optional):** nach x265 in hoher Qualität. HEVC, AV1, HDR und 4K werden nie angefasst.
5. **Umbenennen und verschieben:** FileBot benennt alles Plex-gerecht um, dann geht es in deine Bibliothek.

Dazu gibt es eine **Weboberfläche** im Browser, in der du alles siehst und einstellst.

### Die Module – nimm nur, was du brauchst

Beim Installieren wählst du aus, was laufen soll. Alles lässt sich später nachrüsten.

| Modul | Auf Deutsch | Brauchst du, wenn … |
|-------|-------------|---------------------|
| `download` | lädt von deiner FTP-Site | … du überhaupt etwas laden willst (fast immer: ja) |
| `irc` | hört im IRC-Channel auf neue Releases | … deine Site Releases im IRC ankündigt. Ohne: der Watcher schaut alle 60 s selbst nach |
| `process` | entpacken, encodieren, umbenennen, verschieben | … das Zeug fertig in Plex landen soll. Ohne: **reiner Downloader** |
| `library` | merkt sich, was du schon hast | … du keine Dupes willst, nur gute Filme (IMDb-Rating, Genres) oder Serien ab Staffel 1 |
| `telegram` | schickt dir Nachrichten aufs Handy | … du wissen willst, wenn was schiefgeht |

Die Weboberfläche ist immer dabei.

---

## 2. Was brauche ich?

**Pflicht:**
- Einen **Linux-Server**: Unraid, Debian oder Ubuntu (64 Bit, Intel/AMD oder ARM).
- **Docker** *oder* **systemd** (hat jedes normale Debian/Ubuntu). Auf Unraid ist Docker schon da.
- **root-Rechte** (`sudo`).
- Zugang zu einer **FTP-Site mit glftpd** (Host, Port, Benutzer, Passwort).

**Optional, je nach Modul:**
- *irc:* Server bzw. BNC, Nick, Channel und (falls verschlüsselt) den FiSH-Schlüssel.
- *library:* eine **MariaDB**. Hast du keine, legt der Installer eine an. Für den Abgleich mit Plex:
  Plex-URL und Plex-Token.
- *process:* eine **FileBot-Lizenz** (`.psm`-Datei). FileBot, ffmpeg und unrar installiert der Installer selbst.
- *telegram:* Bot-Token und Chat-ID.

Keine Ahnung von Go, Docker-Compose oder JSON? Musst du nicht haben. Der Installer macht das.

---

## 3. Installieren

Melde dich per SSH auf deinem Server an. Bei Unraid geht auch *Terminal* (das `>_`-Symbol oben rechts).

### Weg A: Installer (empfohlen, auch für Unraid)

Neueste Version holen, auspacken, Installer starten:

```bash
cd /tmp
wget https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/releases/download/v2.1.0/media-watcher-lite-2.1.0.zip
unzip media-watcher-lite-2.1.0.zip
cd media-watcher-lite-2.1.0
sudo ./install.sh
```

> Gibt es schon eine neuere Version? Schau unter **[Releases](https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/releases/latest)**
> und ersetze `2.1.0` in den Befehlen durch die neue Nummer.
>
> Kein `wget` oder `unzip` auf dem Server? Lade das ZIP im Browser herunter, entpacke es am PC und kopiere
> den Ordner auf ein Share deines Servers. Dann dort im Terminal `sudo ./install.sh`.

**Bewahre den Ordner auf.** Du brauchst ihn wieder, um Einstellungen zu ändern oder zu updaten.
Weiter mit [Kapitel 4](#4-was-fragt-der-installer).

### Weg B: Unraid-Template (ohne Installer)

Für alle, die lieber in der Unraid-Oberfläche klicken. Hier gibt es keinen Assistenten, du stellst das
meiste danach in der Weboberfläche ein.

1. Im Terminal das Template holen:
   ```bash
   wget -O /boot/config/plugins/dockerMan/templates-user/my-media-watcher-lite.xml \
     https://raw.githubusercontent.com/zer0de-r00tSec/zer0s-media-watcher-lite/main/deploy/unraid/media-watcher-lite.xml
   ```
2. Unraid → **Docker** → **Add Container** → oben bei *Template* `media-watcher-lite` auswählen.
3. Ausfüllen: Ordner (Downloads, Plex-Ziele), FTP-Host/User/Passwort (Web-Login nur bei Bedarf, Standard aus). → **Apply**.
4. Weiter mit [Kapitel 5](#5-die-ersten-schritte-danach). Der Container startet im Dry-Run.

Alternativ für Docker-Compose-Fans: [`docker-compose.yml`](docker-compose.yml) anpassen und `docker compose up -d`.

---

## 4. Was fragt der Installer?

Keine Panik: Fast jede Frage hat eine Vorgabe in `[Klammern]`. **Enter** übernimmt sie.
Die Reihenfolge:

1. **Betriebsart:** Docker (empfohlen, auf Unraid immer) oder nativ (systemd-Dienst).
2. **Pfade:** wo Konfiguration und Daten liegen (`appdata`), wohin geladen wird, Zeitzone, Port der
   Weboberfläche (Vorgabe `8085`).
3. **Module:** für jedes Modul `j` oder `n`.
4. **Weboberfläche:** Benutzer und Passwort.
5. **Pro Modul die Details**, zum Beispiel:
   - *download:* FTP-Host, Port, Benutzer, Passwort, TLS und deine **Sections**: der Pfad auf der Site
     (z. B. `/MOVIE-DE-1080p`), der lokale Ordner (z. B. `Filme`) und Filter (siehe [Kapitel 6](#6-filter-für-einsteiger)).
   - *irc:* Server, Nick, Channel, Bot-Nick, FiSH-Schlüssel.
   - *process:* wo deine Plex-Ordner liegen, ob encodiert werden soll, die FileBot-Lizenz.
   - *library:* vorhandene MariaDB nutzen oder neue anlegen, Plex-URL und Token.
   - *telegram:* Token und Chat-ID.
6. **Dry-Run?** Sag hier **ja**. Dann zeigt der Watcher nur an, was er tun *würde*, und lädt noch nichts.
   Perfekt zum Ausprobieren.

Am Ende zeigt er dir unter **Fertig** die Adresse der Weboberfläche, z. B. `http://192.168.1.10:8085/`,
und wie du an das Log kommst.

Passwörter und Tokens landen in einer eigenen Datei, die nur root lesen kann – **nie** in der `config.json`.

---

## 5. Die ersten Schritte danach

1. **Weboberfläche öffnen:** die Adresse vom Ende des Installers im Browser aufrufen und anmelden.
2. **Einstellungen → Sections & Filter → „Filter testen“:** einen Release-Namen einfügen, z. B.
   `Some.Movie.2025.German.DL.1080p.BluRay.x264-GRP`. Du siehst sofort, ob und in welche Section er geladen würde.
3. **Ein paar Stunden im Dry-Run laufen lassen.** Unter *Downloads* steht, was er laden *würde*.
   Passt alles? Gut.
4. **Einstellungen → Ablauf → Dry-Run ausschalten → Speichern.** Ab jetzt wird wirklich geladen.

> **Beim allerersten Start wird nichts geladen, was schon auf der Site liegt.** Das ist Absicht, sonst würde er
> die halbe Site ziehen. Geladen wird nur, was danach neu dazukommt.

---

## 6. Filter für Einsteiger

Filter entscheiden, was geladen wird. Pro Section eine Zeile pro Filter, **einer muss passen**.
Leer = alles aus der Section. Die Schreibweise kennst du vielleicht aus FTPRush, die geht 1:1.

| Ich will … | Filter |
|------------|--------|
| nur deutsche Releases | `/(?i)(?=.*german)/` |
| deutsch **und** 1080p | `/(?i)(?=.*german)(?=.*1080p)/` |
| deutsch, BluRay oder WEB, ab 2020 | `/(?i)(?=.*german)(?=.*202[0-9])(?=.*[._-](bluray\|web)[._-])/` |
| nur dieses und letztes Jahr | `/(?i)(?=.*german)(?=.*({YEAR}\|{LASTYEAR}))/` |
| alles außer „subbed“ | `/(?i)(?=.*german)(?!.*subbed)/` |

So liest du das:
- `(?i)` = Groß-/Kleinschreibung egal.
- `(?=.*WORT)` = **muss** WORT enthalten.
- `(?!.*WORT)` = darf WORT **nicht** enthalten.
- `{YEAR}` / `{LASTYEAR}` = wird automatisch zum aktuellen Jahr bzw. Vorjahr.

Ausprobieren kostet nichts: **Filter testen** in der Oberfläche zeigt sofort, was passt.

Nukes (`[NUKED]-…`), unvollständige Releases und komplette Disc-Images (BDMV, ISO) werden automatisch übersprungen.

---

## 7. Regeln je Section

*(braucht das Modul `library`)*

Jede Section kann eigene Regeln haben, egal wie viele Sections du hast. Zu finden unter
**Einstellungen → Bestand → Regeln je Section**.

**Modus:**
- **globale Regeln:** die Regeln oben auf derselben Seite (Standard).
- **eigene Regeln:** eigene Genres, Mindest-Rating, Mindest-Stimmen, Serien-Liste, „nur ab Staffel 1“.
- **ohne Prüfung:** einfach alles laden, was der Filter durchlässt.

**Art** – wie die Section zählt:
- **Film**, **Film 4K**, **Serie**, **Doku** oder **automatisch** (der Release-Name entscheidet).
- *Film 4K* ist eine eigene Sammlung: ein 4K-Release ist **kein** Dupe, nur weil du die 1080p-Fassung schon hast.

So könnte es aussehen:

| Section | Modus | Art | Regeln |
|---------|-------|-----|--------|
| Filme | global | automatisch | Sci-Fi, Thriller, ab IMDb 6.5 |
| Filme-4K | global | Film 4K | wie oben |
| Serien | eigene | Serie | nur Serien von meiner Serien-Liste |
| Dokus | eigene | Doku | nur Genre *Documentary*, egal welches Rating, ohne Staffel-1-Zwang |

Dupes werden immer vermieden: BluRay schlägt WEB, ein REPACK ersetzt das Original, ein PROPER gilt als Dupe.

Unter **Bestand → Entscheidungen** siehst du, was geladen oder übersprungen wurde (20 pro Seite).
**Liste leeren** löscht nur die übersprungenen Einträge – die geladenen bleiben, daran erkennt das Programm Dupes.

---

## 8. Updaten, Module nachrüsten, Deinstallieren

Starte den Installer einfach noch mal. Er merkt, dass schon alles installiert ist, und zeigt ein Menü:

```
sudo ./install.sh

  1) Module hinzufügen/entfernen
  2) Einstellungen eines Moduls neu abfragen
  3) Aktualisieren (Programm/Image neu, Einstellungen bleiben)
  4) Status anzeigen
  5) Deinstallieren
  6) Beenden
```

**Update auf eine neue Version:** neues ZIP laden und auspacken (wie in [Kapitel 3](#3-installieren)),
im **neuen** Ordner `sudo ./install.sh` → **Aktualisieren**. Deine Einstellungen bleiben erhalten.

**Mit Unraid-Template (Weg B):** Docker-Tab → *Check for Updates* → *Apply Update*.

Beim Deinstallieren fragt der Installer, ob die Konfiguration weg soll. Deine Downloads bleiben in jedem Fall liegen.

---

## 9. Hilfe, es geht nicht!

**Wo sehe ich, was los ist?**
In der Weboberfläche unter **Log**. Oder auf dem Server:
- Docker: `docker logs -f media-watcher-lite`
- nativ: `journalctl -u media-watcher-lite -f`

Mehr Details: Einstellungen → Ablauf → Log-Level auf `debug`. Bei jedem Start steht oben im Log ein Block mit der laufenden Version.
In der Übersicht hat jeder Eintrag den Knopf **Log kopieren** – praktisch fürs Issue.

| Problem | Wahrscheinliche Ursache |
|---------|------------------------|
| Es wird nichts geladen | **Dry-Run** ist noch an. Oder der Release lag schon beim ersten Start auf der Site. Oder der Filter passt nicht – *Filter testen* hilft. |
| IRC verbunden, aber keine Releases | Der Channel ist FiSH-verschlüsselt und der Schlüssel fehlt oder ist falsch. Einstellungen → Ablauf → Haken bei *Reiter „Announces“*, dann zeigt die Übersicht dort die rohen IRC-Zeilen. Bei CBC-Schlüsseln `cbc:` davorschreiben. |
| Ein Feld in den Einstellungen ist grau | Es wird über eine Variable festgelegt. Im Installer unter *Einstellungen eines Moduls neu abfragen* ändern (bzw. im Unraid-Template). |
| Download startet nicht, wartet ewig | Zu wenig Platz. Er braucht die doppelte Release-Größe plus Reserve (`min_free_gb`, Vorgabe 50 GB). |
| Release übersprungen, du willst ihn aber | Reiter **Bestand** → beim Eintrag **trotzdem laden …**. Bei Serien geht auch gleich die ganze Staffel oder „Serie aufnehmen“, und fehlende Genres kannst du direkt erlauben. |
| Transfer bricht ab: „Ziel nicht eingehängt“ | Das Ziel im Profil passt nicht zum Mount (z. B. alte IP statt Servername in Unassigned Devices) oder der Share ist nicht eingehängt. Prüfen mit `docker exec media-watcher-lite df -h \| grep /dest`. |
| Port 8085 belegt | Installer → *Einstellungen eines Moduls neu abfragen* → Port. |
| Bestand „nicht bereit“ | MariaDB nicht erreichbar (Host, Port, Passwort prüfen). Bis dahin wird sicherheitshalber alles geladen. |

Immer noch fest? Mach ein [Issue](https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/issues) auf
und häng den Log-Ausschnitt an. **Vorher Passwörter, Hostnamen und Channel-Namen rausnehmen!**

---

## 10. Sicherheit

- Passwörter und Tokens stehen nur in der Env-Datei (nur root darf sie lesen) bzw. in den maskierten
  Template-Variablen, nie in `config.json`. Die Weboberfläche zeigt sie nicht an.
- Stell die Weboberfläche **nicht** ins Internet. Sie ist für dein Heimnetz gedacht. Von unterwegs: VPN.
- Benutze den Watcher nur für Inhalte, die du laden darfst.

---

## 11. Für Entwickler

Geschrieben in Go, nur Standardbibliothek, keine externen Abhängigkeiten.

```bash
go test ./...
go run ./cmd/media-watcher -config ./config.json -dry-run -debug
go run ./tools/devsite -root ./site   # lokale FTPS-Test-Site zum Ausprobieren
scripts/package.sh                    # Installationspaket dist/media-watcher-lite-<VERSION>.zip bauen
```

| Ordner | Inhalt |
|--------|--------|
| `cmd/`, `internal/` | Quellcode |
| `installer/` | `install.sh`, die Dockerfiles für den Installer und die README im Paket |
| `scripts/package.sh` | baut das Installationspaket (Programm für amd64 + arm64, Installer, Quellcode) |
| `Dockerfile`, `Dockerfile.slim` | Images für ghcr.io: mit bzw. ohne Verarbeitung |
| `deploy/unraid/` | Unraid-Template |
| `docs/HANDBUCH.md` | alles im Detail, inkl. Konfigurationsreferenz |

GitHub Actions testet jeden Push und baut die Images `ghcr.io/zer0de-r00tsec/zer0s-media-watcher-lite:latest`
und `:latest-slim`.

**Neues Release:** `VERSION` anpassen, committen, dann `git tag v2.1.1 && git push origin v2.1.1`.
Die Action testet, baut die Images und hängt das fertige ZIP an das Release.
