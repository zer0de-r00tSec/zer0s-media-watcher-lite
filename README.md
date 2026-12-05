# media-watcher-lite

Die modulare Ausgabe von [media-watcher](https://github.com/zer0de-r00tSec/zer0-media-watcher-full) – ohne
NFO-Trade, jeder Teil als Modul, mit Installer für Docker (auch Unraid) und systemd.

**Schnellstart:** Release-ZIP von der [Releases-Seite](https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite/releases)
laden (oder selbst bauen: `scripts/package.sh`), entpacken, `sudo ./install.sh` – Details in
[`installer/README.md`](installer/README.md).

Lädt passende Releases per FTPS direkt von der Site (glftpd), prüft sie per SFV, entpackt,
encodiert optional nach x265, benennt per FileBot um und verschiebt sie über das LAN in die
Plex-Bibliothek. Jeder Teil ist ein Modul und lässt sich weglassen – auch als reiner Downloader. Alternativ erkennt er weiterhin Releases, die FTPRush ablegt.
Läuft als Docker-Container auf Unraid, mit Web-Oberfläche.

Nachfolger des Python-Scripts `watch_and_process` – gleiche Abläufe, aber mit Status pro
Release, Retry, Erkennung von Film/Serie/Doku/4K und ohne die Datenverlust-Bugs des alten Scripts.

---

## Module

Alles außer der Weboberfläche ist optional. `install.sh` fragt bei der Installation, was laufen soll,
und rüstet Module später nach (erneut starten → *Module hinzufügen/entfernen*).

| Modul | Schalter | Was |
|-------|----------|-----|
| download | `ftp.enabled` | FTPS-Download von der Site, Filter, SFV-Prüfung, Retry aus dem Archiv |
| irc | `irc.enabled` | IRC-Announces als Auslöser (braucht download), sonst Polling |
| process | `process.enabled` / `MW_PROCESS_ENABLED` | Entpacken, Untertitel, Encode, FileBot, Transfer |
| library | `library.enabled` | Bestand: MariaDB, IMDb-Daten, Plex-Abgleich, Dupe-Regeln |
| telegram | `telegram.enabled` | Benachrichtigungen |

**Ohne „process“** ist der Watcher ein reiner Downloader: Nach 100 % SFV wird der Release nach
`done_root/<Section>/<Release>` verschoben (leer = bleibt in `watch_root`). Es gibt dann keinen
Complete-Marker, keine Profile und keine Ziele; die Section-Ordner sind frei wählbar. Programme wie
unrar, ffmpeg und FileBot werden nicht gebraucht, das Docker-Image ist dann klein (`…-slim`).

**Installer** (`install.sh` im Release-ZIP): Docker (auch Unraid) oder nativ mit systemd. Er fragt alle
Werte ab, schreibt `config.json` (über `media-watcher config set …`) und die Secrets in eine
Env-Datei (nur root lesbar), installiert die nötigen Programme bzw. baut das passende Image und
startet den Dienst. Für eine neue MariaDB legt er Datenbank und Benutzer selbst an.

`media-watcher config` bearbeitet die Konfiguration ohne Oberfläche:
```bash
media-watcher config -config /config/config.json set process.enabled:=false done_root=/media/fertig
media-watcher config -config /config/config.json get ftp.sections
media-watcher config -config /config/config.json check
```
`schlüssel=text` setzt einen String, `schlüssel:=json` einen JSON-Wert; Listen mit Index (`ftp.sections.0.local`).

---

## Aufbau

```
Site (glftpd)          Unraid B (Encoding, dieser Container)               Unraid A (NAS, Plex)
  │  FTPS (AUTH TLS, PROT P)
  └────────▶ /mnt/user/downloads/incoming/<Section>/<Release>/      ← einziger Download
                 SFV-Prüfung → Marker [VOLLSTÄNDIG nF]
                 Untertitel → Entpacken → Aufräumen → Encode → FileBot
                 (alles lokal auf Unraid B: nur Umbenennen, kein Kopieren)
                          │
                          └──────SMB/NFS (Unassigned Devices)──────▶ Filme/Movies, Serien/TV Shows …  ← einzige Kopie
```

Ohne FTP-Modul (`ftp.enabled: false`) funktioniert alles wie vorher mit FTPRush: FTPRush lädt per
SMB nach `incoming/`, der `[VOLLSTÄNDIG]`-Ordner startet die Verarbeitung.

Ablauf pro Release:

| # | Schritt | Details |
|---|---------|---------|
| 1 | Erkennen | Ordner mit `[VOLLSTÄNDIG` im Namen; Release muss `settle_sec` lang unverändert sein |
| 2 | Untertitel | `subs/*.rar` entpacken, gewünschte Sprachen (`subs.keep`) in den Release-Ordner holen |
| 3 | Entpacken | alle Archive (`.part01.rar`, `.rar`+`.r00`, auch in `CD1/CD2`). **Fehler = Abbruch, nichts wird gelöscht** |
| 4 | Aufräumen | `.rar/.rNN/.sfv/.nfo/…`, `Sample/`, `Proof/`, `subs/`, Dot-Files, 0-Byte-Dateien |
| 5 | Encode | je Profil: `never`, `x265` (CPU) oder `nvenc` (GPU) – siehe unten |
| 6 | FileBot | `-rename --db TheMovieDB/TheTVDB --format {plex}` in einen Arbeitsordner |
| 7 | Transfer | ins Ziel-Profil; über Netz: Kopie als `.mwpartial`, fsync, Größenprüfung, dann Rename |
| 8 | Abschluss | Marker + Release-Ordner löschen, optional Telegram |

Der `[VOLLSTÄNDIG]`-Ordner wird erst **am Ende** gelöscht. Schlägt etwas fehl, bleibt der Release
unverändert liegen, steht in der Oberfläche auf „failed“ und kann per Knopf erneut gestartet werden.
Wird der Container mitten im Job gestoppt, setzt er beim nächsten Start dort fort.

---

## Ablauf

1. **IRC:** Der Bot sitzt im Announce-Channel. `[NEU] :: [SECTION] :: [Release]` → Filter der Section
   prüfen. `[KOMPLETT] :: [SECTION] :: [Release]` → Download startet sofort.
2. **Download** ohne Sample, Proof, Extras, Covers, NFO, Bilder und Dotfiles. Von der Site gesperrte
   Dateien (553) werden übersprungen.
3. **CRC:** Alle Dateien laut SFV vorhanden und korrekt (100 %). Fehlerhafte Dateien werden gelöscht
   und neu geladen, fehlende nachgeladen – bis zu 50 Versuche (30 s Pause). Klappt es nicht, wird der
   Ordner gelöscht („Incomplete gelöscht“, auch per Telegram). Findet die Verarbeitung vor dem Entpacken
   noch einen Fehler, gibt sie den Release zum Nachladen an den Download zurück.
4. **Entpacken:** `Subs/` entpacken, nur **Forced-DE**-Untertitel in den Hauptordner, Haupt-RAR entpacken.
5. **Aufräumen:** Es bleiben nur das Video und der Forced-Sub.
6. **x265** (je Profil), dann Video und Sub auf den **Release-Namen** umbenennen.
7. **FileBot** gleicht über den Release-Namen ab und benennt nach `{plex}`.
8. **Verschieben** ins LAN (Plex-Server).

**Retry** lädt aus `/<SECTION>/<Release>`, ist der Release dort weg, aus `/_ARCHIVE/<SECTION>/<Release>`.

Ohne IRC fragt der Container die Site regelmäßig ab und wartet auf den COMPLETE-Ordner des Zipscripts.

### Fehlersuche IRC
*Einstellungen → Verarbeitung → Debug* einschalten. Dann gibt es in der Übersicht den Tab **Announces**: oben jede erkannte [NEU]/[KOMPLETT]-Zeile mit Ergebnis, darunter die
**Rohzeilen** aus dem Announce-Channel (oder allen Channels des BNC). Steht dort
„verschlüsselt (FiSH)“, den Blowfish-Schlüssel des Channels als `MW_IRC_FISH_KEY` eintragen
(CBC-Schlüssel mit `cbc:` davor).

## FTP-Download (ersetzt FTPRush)

Ablauf:

1. Alle `poll_interval_sec` (Standard 60 s) werden die Sections der Site gelistet.
2. **Erster Start:** Alles, was schon auf der Site liegt, wird übersprungen. Geladen wird nur, was
   danach erscheint (`backfill: true` lädt auch Vorhandenes).
3. Neuer Release → **Filter**. Passt er, steht er in der Oberfläche unter *Downloads* auf `waiting`.
4. Sobald das Zipscript den COMPLETE-Ordner anlegt (`[BOT] - ( 34575M 73F - COMPLETE ) - [BOT]`),
   wird geladen: alle Dateien inkl. `Subs/`, ohne `Sample/` und `Proof/`. Abgebrochene Dateien werden
   per REST fortgesetzt, auch nach einem Container-Neustart.
5. **SFV-Prüfung** (CRC32) für Release und `Subs/`. Fehlerhafte Dateien werden einmal neu geladen,
   danach schlägt der Download fehl.
6. Erst dann wird lokal `[VOLLSTÄNDIG 73F]` angelegt – ab da übernimmt die normale Verarbeitung.

Vor dem Start wird geprüft, ob genug Platz frei ist (doppelte Release-Größe für Archive und
entpackten Inhalt + `min_free_gb`). Sonst wartet der Download, bis wieder Platz ist.

### Zugangsdaten
Im Unraid-Template bzw. in `docker-compose.yml`:
`MW_FTP_HOST`, `MW_FTP_PORT`, `MW_FTP_USER`, `MW_FTP_PASS` (maskiert).
Das Passwort steht nicht in `config.json` und wird in der Oberfläche nicht angezeigt.

### Filter
FTPRush-Filter können 1:1 übernommen werden – auch mit `var %Name = /…/`:

```json
"sections": [
  {
    "remote": "/PFAD/ZUR/SECTION",
    "local": "Filme",
    "filters": ["/(?i)(?=.*german)(?=.*202[0-9])(?=.*[._-](bluray|web)[._-])/"],
    "exclude": []
  }
]
```

- Mehrere `filters` = einer davon muss passen.
- `(?=.*X)` = muss enthalten, `(?!.*X)` = darf nicht enthalten, z.B. `(?!.*subbed)`.
- `{YEAR}` / `{LASTYEAR}` werden durch das aktuelle Jahr / Vorjahr ersetzt:
  `/(?i)(?=.*german)(?=.*({YEAR}|{LASTYEAR}))/` lädt nur Releases von 2025 und 2026.
- `exclude` (pro Section und global in `ftp.exclude`) sind normale Regex. Standardmäßig ausgeschlossen:
  `[NUKED]-…`/`(incomplete)-…` und komplette Disc-Images (`COMPLETE.BLURAY`, `BDMV`, `ISO`, `DVDR`),
  weil daraus keine MKV entsteht.
- `[._-](bluray|web)[._-]` statt nur `web`, damit Titel wie „Spiderweb“ nicht treffen.

### Einstellungen

| Feld | Standard | |
|------|----------|---|
| `tls` | `explicit` | AUTH TLS; `none` für unverschlüsselt |
| `insecure_skip_verify` | `true` | selbstsignierte glftpd-Zertifikate akzeptieren |
| `protect_data` | `true` | Datenkanal verschlüsseln (PROT P) |
| `passive_use_host` | `true` | PASV-IP ignorieren, Host-Adresse nutzen (Sites hinter NAT) |
| `connections` | `1` | parallele Datenverbindungen; Polling braucht einen weiteren Login |
| `complete_regex` | `(?i)\d+F\s*-\s*COMPLETE` | erkennt den COMPLETE-Ordner des Zipscripts |
| `skip_dirs` | `sample`, `proof` | werden nicht geladen |
| `skip_files` | `*.nzb`, `*-missing`, `*.bad`, `*.url` | Dateimuster, die nicht geladen werden |

Dotfiles (`.message`, `.imdb`, `.debug`, `.date` …) werden nie geladen. Verweigert die Site eine
Datei mit `553 … is marked unretrievable` (glftpd `noretrieve`), wird sie übersprungen und der
Release läuft trotzdem durch.
| `min_free_gb` | `50` | Reserve auf der Download-Platte |

Zum Ausprobieren ohne echte Site: `go run ./tools/devsite -root ./site` startet eine lokale FTPS-Test-Site.

---

## Logs

- **Log-Level** `debug | info | warn | error`: auf der Log-Seite umschaltbar (wirkt sofort, wird gespeichert),
  in den Einstellungen unter „Ablauf“ oder per `MW_LOG_LEVEL` (dann in der Oberfläche gesperrt).
  `info` ist der Normalbetrieb; kleinteilige Zwischenschritte (Umbenennen, Aufräumen, SFV ok …) stehen nur noch bei `debug`.
- Der Haken „Reiter Announces“ zeigt nur noch die Rohzeilen in der Übersicht und schaltet das Log **nicht** mehr auf Debug.
- **Log löschen** auf der Log-Seite leert die Seite und `media-watcher.log`.
- **Aufbewahrung** `log_tage` (Standard 3): `media-watcher.log` und die Log-Seite behalten nur so viele Tage,
  aufgeräumt wird beim Start und stündlich. `0` = unbegrenzt.
- Das Docker-Log (Unraid „Logs“) verwaltet Docker selbst – Größe/Anzahl stellst du in Unraid unter
  *Einstellungen → Docker* (Log-Rotation) ein.

## Bestand: IMDb, Plex und Dupe-Regeln (MariaDB)

Optional. Ist der Bestand an, wird **vor jedem Download** geprüft, ob das Release gebraucht wird.
Alles liegt in einer MariaDB, Tabellen mit Präfix `mw_`. Der Client ist eingebaut, es braucht kein Zusatzpaket.

**Ablauf je Release** (bei `[KOMPLETT]` bzw. COMPLETE auf der Site):

1. Die NFO wird gelesen (nur sie, ein paar KB). Darin steht fast immer der IMDb-Link (`tt1234567`).
   Ohne Link wird über Titel und Jahr aus dem Release-Namen gesucht.
2. **IMDb-Daten** (Genres, Rating, Stimmen) kommen aus den
   [IMDb-Datasets](https://developer.imdb.com/non-commercial-datasets/). Sie werden täglich in `mw_titles`
   geladen und sind für private Nutzung frei. Ganz neue Titel, die dort noch fehlen, fragt der Watcher
   optional bei [OMDb](https://www.omdbapi.com) ab (`MW_OMDB_KEY`, 1.000 Abfragen pro Tag frei).
3. **Regeln** (Einstellungen → Bestand):

| Regel | Standard | |
|-------|----------|---|
| IMDb mindestens / Stimmen mindestens | aus | z. B. 6.5 und 500 |
| ohne IMDb-Daten / zu wenige Stimmen | laden | neue Releases haben oft erst wenige Stimmen |
| Nur diese Genres | – (alle) | **Erlaubt-Liste**, aktiv sobald gefüllt: nur Titel mit mindestens einem dieser Genres, z. B. `Sci-Fi, Thriller` |
| Serien nur von der Serien-Liste | aus | **Erlaubt-Liste** für Serien: nur Serien von der Liste im Reiter „Bestand“, dafür mit allen Staffeln. Genre und Rating zählen dort nicht. |
| Genres ausschließen | – | z. B. `Horror, Reality-TV` (englische IMDb-Namen) |
| neue Serien nur ab S01 | an | Einstieg nur mit S01E01 oder dem S01-Pack. Danach wird die Serie verfolgt. |
| Plex-Datei ohne Quelle gilt als | BluRay | FileBot benennt um, dann ist WEB/BluRay nicht mehr erkennbar |

   Laufende Serien (verfolgt oder schon in Plex) werden immer komplett geladen, auch mit schlechtem Rating.

   **Regeln je Section** (Einstellungen → Bestand → *Regeln je Section*): Jede Section – egal wie viele –
   bekommt einen Modus und eine Art.

| Modus | |
|-------|---|
| globale Regeln | die Regeln oben (Standard für jede Section ohne Eintrag) |
| eigene Regeln | eigene Werte für Rating, Stimmen, Erlaubt-/Ausschluss-Genres, Serien-Liste und S01 |
| ohne Prüfung | alles laden, was der Filter durchlässt; wird trotzdem als Bestand gemerkt |

| Art | wirkt im Bestand |
|-----|------------------|
| automatisch | Release-Name entscheidet. Mit Verarbeitung: Section mit Profil `movie4k` zählt als Film 4K. |
| Film | alles ist ein Film, auch wenn der Name nach Serie aussieht |
| Film 4K | Film, gehört zur 4K-Sammlung – auch ohne `2160p` im Namen (kein Dupe gegen die 1080p-Fassung) |
| Serie | alles ist eine Serie (IMDb-Suche nach Serien, Staffel/Episode zählen) |
| Doku | Film oder Serie wie im Namen; sinnvoll mit eigenen Regeln, z. B. nur `Documentary, History`, ohne S01-Zwang |

   Beispiel: *Filme* global mit `Sci-Fi, Thriller` ab 6.5, *Filme-4K* global mit Art „Film 4K“, *Serien* eigene
   Regeln nur von der Serien-Liste, *Dokus* eigene Regeln nur `Documentary` ohne Rating. Der Filtertest im Reiter
   „Sections & Filter“ zeigt pro Section, welche Regeln greifen.

4. **Dupe-Regeln** gegen Plex-Bestand und eigene Downloads:

| Vorhanden | Neu | Ergebnis |
|-----------|-----|----------|
| nichts | WEB oder BluRay | laden |
| WEB | BluRay | **Upgrade**: laden, alte Datei wird ersetzt |
| BluRay | WEB | Dupe, übersprungen |
| gleiche Quelle | gleiche Quelle | Dupe, übersprungen |
| gleiche Quelle | REPACK | laden und ersetzen (das Original war fehlerhaft) |
| gleiche Quelle | PROPER | Dupe, übersprungen |

   4K ist eine eigene Sammlung und wird nur gegen 4K geprüft. Bei Serien zählt Staffel und Episode.
   Ein Staffel-Pack deckt alle Episoden der Staffel ab.
   „Ersetzen“ funktioniert, weil FileBot denselben Namen vergibt. Der Transfer überschreibt dann die
   Zieldatei, unabhängig von `transfer.conflict`.

**Übersprungene Releases** stehen in der Übersicht unter *Fertig* mit Grund. Mit *Retry* lassen sie sich
trotzdem laden. Im **Dry-Run** wird die Entscheidung nur angezeigt („würde überspringen – Dupe: BluRay
vorhanden“) und nicht gespeichert.

**Täglicher Abgleich:** IMDb um 3 Uhr, Plex um 4 Uhr (einstellbar, `-1` = aus). Läuft der letzte Abgleich
länger als 26 Stunden zurück, startet er gleich beim Containerstart. Plex liefert alle Filme und Episoden mit
IMDb-ID, Auflösung und Dateipfad nach `mw_library`.

**Reiter „Bestand“** in der Übersicht: Stand von IMDb und Plex (mit ↻ sofort abgleichen), die letzten
Entscheidungen mit Grund, Rating und Genres, sowie die verfolgten Serien. Eine Serie kann man dort auch von Hand
verfolgen, dann wird sie ab jeder Staffel geladen. Ist „Serien nur von der Serien-Liste“ an, ist diese Liste die
Erlaubt-Liste. Mit *Serien aus Plex übernehmen* landen alle Serien aus dem Plex-Bestand auf einmal darauf.

IMDb-Genres (englisch): Action, Adventure, Animation, Biography, Comedy, Crime, Documentary, Drama, Family,
Fantasy, History, Horror, Music, Musical, Mystery, News, Reality-TV, Romance, Sci-Fi, Sport, Talk-Show,
Thriller, War, Western.

**Ist die Datenbank nicht erreichbar**, wird geladen und nicht übersprungen. Ein Dupe ist besser als ein
verpasstes Release.

### Einrichtung

In der MariaDB (z. B. per `docker exec -it mariadb mariadb -u root -p`):

```sql
CREATE DATABASE mediawatcher CHARACTER SET utf8mb4;
CREATE USER 'mediawatcher'@'%' IDENTIFIED BY 'geheim';
GRANT ALL ON mediawatcher.* TO 'mediawatcher'@'%';
```

Der Benutzer braucht das Standard-Anmeldeverfahren `mysql_native_password`. `IDENTIFIED BY` legt ihn so an.
Dann im Container-Template `MW_DB_HOST`, `MW_DB_PASS`, `MW_PLEX_URL` und `MW_PLEX_TOKEN` setzen und unter
Einstellungen → Bestand einschalten. Die Tabellen legt der Watcher selbst an. Der erste IMDb-Import dauert
einige Minuten (rund 1,5 Mio. Titel).

Den **Plex-Token** findest du in Plex Web: bei einem Film *⋯ → Info → XML anzeigen*, in der URL steht
`X-Plex-Token=…`.

## Encoding und Qualität

Höchste Qualität = **nicht encodieren**. Darum gilt in jedem Profil:

- Codecs aus `skip_codecs` (Standard: `hevc`, `av1`) werden nie angefasst.
- HDR10/HLG/Dolby Vision (`skip_hdr`) werden nie angefasst – die Metadaten gingen sonst verloren.
- Alle Tonspuren, Untertitel, Kapitel und Anhänge bleiben erhalten (`-map 0`); das alte Script hat
  hier nur eine Tonspur übernommen.
- Das Ergebnis ersetzt das Original nur, wenn die Laufzeit stimmt und es kleiner ist (`keep_if_larger`).

Profil-Einstellungen (`profiles.<name>.encode`):

| Feld | Standard | Bedeutung |
|------|----------|-----------|
| `mode` | `never` | `never`, `x265` (Software, beste Qualität) oder `nvenc` (GPU, schnell) |
| `crf` | `18` | x265-Qualität. 16–18 ≈ visuell verlustfrei, 20–22 kleiner |
| `preset` | `slow` | x265-Preset. `slower` = minimal besser, deutlich langsamer |
| `ten_bit` | `true` | 10-Bit-Ausgabe (weniger Banding, auch bei 8-Bit-Quellen sinnvoll) |
| `threads` | `6` | x265-Threads pro Encode (0 = alle) |
| `tune` | – | z.B. `grain` für körnige Filme, `animation` |
| `nvenc_cq` / `nvenc_preset` | `19` / `p7` | nur bei `mode: nvenc` |
| `extra_args` | `[]` | zusätzliche ffmpeg-Argumente |

**Zur GPU (GT 730, GK208):** Diese Karte hat nur einen H.264-Encoder (Kepler), kein HEVC.
Sie ist für diesen Container nicht nutzbar. `nvenc` ist für eine spätere Karte gedacht (ab GTX 16xx/RTX 20xx
lohnt es sich qualitativ) und braucht dann das Unraid-Plugin „Nvidia Driver“ sowie im Template
`--runtime=nvidia` und `NVIDIA_VISIBLE_DEVICES`.

CPU-Last (Ryzen 7 3800X, 16 Threads): `encode_workers: 2` erlaubt höchstens zwei Encodes
gleichzeitig, jeder mit `threads: 6` (x265-Threadpool). Damit bleiben rund 4 Threads frei, und
`encode_nice: 10` gibt allen anderen Prozessen Vorrang. Entpacken und Transfer weiterer Releases
laufen nebenher (`workers` ist immer mindestens `encode_workers + 1`).

---

## Einrichtung auf Unraid (Server B)

### 1. Download-Share
Share `downloads` anlegen (am besten auf Cache/SSD oder einer schnellen Platte). Mit FTP-Modul legt der
Container `incoming/<Section>` selbst an. Nur bei Betrieb mit FTPRush lädt dieser nach
`\\<SERVER>\download\incoming\` mit den Unterordnern `Filme`, `Filme-4K`, `Serien`, `Dokus`.

### 2. Plex-Shares von Server A einbinden
Plugin **Unassigned Devices** (+ „Unassigned Devices Plus“) installieren → *Add Remote SMB/NFS Share* →
die Shares `Filme`, `Filme-4K`, `Serien`, `Dokus` von `NAS` einbinden, „Auto mount“ aktivieren.
Sie erscheinen unter `/mnt/remotes/NAS_Filme` usw. NFS ist zwischen zwei Unraid-Servern
meist schneller und robuster als SMB.

### 3. Image
GitHub Actions baut bei jedem Push auf `main` die Images `ghcr.io/zer0de-r00tsec/zer0s-media-watcher-lite:latest` (mit Verarbeitung) und `:latest-slim` (ohne Verarbeitung, als `--user 99:100` starten)
(vorher laufen alle Tests). Ist das Repo privat, ist auch das Image privat: einmal auf Unraid
`docker login ghcr.io -u zer0de-r00tSec` mit einem Personal Access Token (Scope `read:packages`).
Update: im Docker-Tab „Check for updates“ bzw. `docker pull`.

Selbst bauen geht auch:
```bash
git clone https://github.com/zer0de-r00tSec/zer0s-media-watcher-lite.git /mnt/user/appdata/media-watcher-lite-src
cd /mnt/user/appdata/media-watcher-lite-src
docker build -t ghcr.io/zer0de-r00tsec/zer0s-media-watcher-lite:latest --build-arg VERSION=$(git describe --always) .
```

### 4. Container anlegen
`deploy/unraid/media-watcher-lite.xml` nach `/boot/config/plugins/dockerMan/templates-user/my-media-watcher-lite.xml`
kopieren → Docker → *Add Container* → Template `media-watcher-lite` wählen.
Alternativ: `docker compose up -d` mit `docker-compose.yml`.

Wichtig: `incoming/` und der Arbeitsordner liegen auf **demselben** Volume (`/media`), damit
FileBot per Rename statt Kopie arbeitet.

### Icon im Docker-Tab
Bei einem privaten Repo kann Unraid das Icon nicht über die URL laden (Fragezeichen). Das Icon liegt
deshalb auch im Image – einmal in den Icon-Cache kopieren:
```bash
for d in /boot/config/plugins/dockerMan/images /var/lib/docker/unraid/images; do
  mkdir -p $d && docker cp media-watcher:/usr/share/media-watcher/icon.png $d/media-watcher-icon.png
done
```
Danach den Docker-Tab neu laden. (Bei einem öffentlichen Repo funktioniert die URL im Template direkt.)

### 5. FileBot-Lizenz
`.psm`-Datei nach `/mnt/user/appdata/media-watcher-lite/` legen und im Template `MW_FILEBOT_LICENSE`
auf `/config/<Dateiname>.psm` setzen. Der Container aktiviert sie beim Start – erneut nur,
wenn sich die Datei ändert.

### 6. Konfiguration
Beim ersten Start wird `/config/config.json` aus `config.example.json` angelegt – mit `dry_run: true`.
Ziele (`profiles.*.dest`) prüfen, Container neu starten, einen Release durchlaufen lassen und in der
Oberfläche den Plan ansehen. Danach `dry_run: false`.

Secrets gehören nicht in die Datei, sondern in die Template-Variablen:
`MW_TELEGRAM_TOKEN`, `MW_TELEGRAM_CHAT_ID`, `MW_WEB_PASSWORD`.

---

## Einstellungen in der Oberfläche

Unter **Einstellungen** lässt sich alles ohne JSON bearbeiten:

- **FTP-Sections:** pro Section an/aus, Ordner auf der Site, lokale Section und die **Allow-Filter**
  (einer pro Zeile; nur diese zählen). Leere Zeile unten = neue Section.
- **Filter testen:** Release-Namen eingeben → zeigt pro Section Treffer, erkannte Art und Ziel.
- FTP-Verbindung, Ziele & Encoding pro Profil, Dry-Run, Parallelität, Telegram.

„Speichern & übernehmen“ prüft alles (auch die Filter), schreibt `config.json` (vorige Version als
`config.json.bak`) und startet den Dienst intern neu. Laufen gerade Downloads oder Encodes, wird erst
danach übernommen – oder sofort per „Jetzt übernehmen“ (unterbrochene Jobs laufen danach weiter).

Passwörter und Tokens stehen nie in `config.json`, sie kommen nur aus den Variablen
(`MW_FTP_PASS`, `MW_TELEGRAM_TOKEN`, `MW_WEB_PASSWORD`). Ist eine Einstellung per Variable festgelegt
(z.B. `MW_FTP_ENABLED`), ist das Feld in der Oberfläche gesperrt – Variable leer lassen, dann gilt der Schalter.

Im **Dry-Run** fragt der FTP-Teil die Site trotzdem ab und zeigt unter *Downloads*, was er laden
**würde** – geladen wird nichts.

## Web-Oberfläche

`http://<SERVER>:8085/`

- **Jobs:** Status, erkannte Art, Profil, aktueller Schritt, Fehlertext, Zielpfade
- **Retry** bzw. **Retry + überschreiben** (wenn die Datei im Ziel schon existiert)
- **✕** entfernt einen Job aus der Liste; liegt der Marker noch da, wird er beim nächsten Scan neu erkannt
- **Logs** (gesamt oder pro Release), **Einstellungen** (siehe oben)
- `GET /api/jobs` liefert alle Jobs als JSON

---

## Konfigurationsreferenz (Auszug)

| Feld | Standard | |
|------|----------|---|
| `watch_root` | `/media/incoming` | darunter die Section-Ordner |
| `work_dir` | `/media/.media-watcher` | FileBot-Ausgabe (temporär) |
| `complete_marker` | `[VOLLSTÄNDIG` | Teilstring des FTPRush-CRC-Ordners |
| `settle_sec` | `15` | so lange muss der Release unverändert sein |
| `workers` / `encode_workers` | `3` / `2` | parallele Jobs / parallele Encodes |
| `encode_nice` | `10` | Priorität der Encodes (0 = normal, 19 = niedrigste) |
| `umask` | `0000` | Dateirechte wie bei Unraid üblich |
| `ignore_keywords` | `proof`, `sample` | ganze Namensbestandteile, kein Teilstring |
| `transfer.conflict` | `skip` | `skip` = Job schlägt fehl, `overwrite` = ersetzen |
| `tools.extractor` | `auto` | `unrar`, sonst `unar` |
| `library.enabled` | `false` | Bestand prüfen (MariaDB nötig) |
| `library.min_rating` / `min_votes` | `0` / `0` | IMDb-Schwellen, 0 = aus |
| `library.unrated` | `grab` | `grab` oder `skip` für Titel ohne (genug) IMDb-Daten |
| `library.allow_genres` | – | Erlaubt-Liste: nur diese IMDb-Genres (leer = alle) |
| `library.series_allow_only` | `false` | nur Serien von der Serien-Liste (`mw_follows`) |
| `library.exclude_genres` | – | IMDb-Genres, die nie geladen werden |
| `library.series_from_s01` | `true` | neue Serien nur ab S01E01 / S01-Pack |
| `library.unknown_source` | `bluray` | Plex-Datei ohne erkennbare Quelle gilt als `bluray` oder `web` |
| `library.imdb_hour` / `plex_hour` | `3` / `4` | Stunde des täglichen Abgleichs, `-1` = aus |
| `library.sections` | – | Regeln je Section, Schlüssel = lokaler Section-Ordner: `{"Dokus": {"mode": "own", "kind": "docu", "allow_genres": ["Documentary"]}}`. `mode` = `global`/`own`/`off`, `kind` = `auto`/`movie`/`movie4k`/`series`/`docu`, sonst dieselben Felder wie oben |

---

## Unterschiede zum alten Script

- Entpack-Fehler → nichts wird gelöscht (vorher: Pipeline lief weiter / RARs wurden entfernt)
- Deutsche Untertitel kommen wirklich mit (vorher löschte der Cleanup `subs/` samt Inhalt; außerdem
  passte `german` auf jeden Untertitel, weil der Release-Name „German“ enthält)
- x265 behält alle Tonspuren, schreibt korrekt `.mkv`, prüft Laufzeit und Größe
- Fehlgeschlagene Releases gehen nicht verloren und lassen sich per Knopf erneut starten
- Kein verpasster Release während langer Encodes, kein Start-Scan, der alles blockiert
- Transfer übers Netz mit Zwischenname und Größenprüfung – keine halben Dateien in Plex
- Telegram-Token nicht mehr im Code, Nachrichten korrekt kodiert

---

## Entwicklung

```bash
go test ./...          # Tests inkl. echtem ffmpeg-Encode (falls installiert)
go run ./cmd/media-watcher -config ./config.json -dry-run -debug
go run ./cmd/media-watcher -config ./config.json -check   # nur Config + Tools prüfen
```

Keine externen Go-Abhängigkeiten (nur Standardbibliothek).

```
cmd/media-watcher/     Einstieg, Flags
internal/config/       Konfiguration, Defaults, Validierung
internal/classify/     Erkennung Film/Serie/Doku/4K
internal/pipeline/     Scanner, Worker, Schritte (Entpacken, Encode, FileBot, Transfer)
internal/state/        Job-Status (JSON, atomar gespeichert)
internal/web/          Oberfläche
internal/notify/       Telegram
internal/ftp/          FTP/FTPS-Client (+ ftptest: Test-Server)
internal/fetch/        Site-Polling, Filter, Download, SFV-Prüfung
tools/devsite/         lokale Test-Site
deploy/unraid/         Unraid-Docker-Template
```
