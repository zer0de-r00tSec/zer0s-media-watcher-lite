#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
#  media-watcher-lite – Installer
#
#  Module (beim Installieren wählbar, später über dieses Script nachrüstbar):
#    download  – FTPS-Download von der Site (glftpd), Filter, SFV-Prüfung
#    irc       – IRC-Announces als Auslöser (braucht download)
#    process   – Verarbeitung: Entpacken, Untertitel, x265, FileBot, Transfer
#    library   – Bestand: MariaDB, IMDb-Daten, Plex-Abgleich, Dupe-Regeln
#    telegram  – Benachrichtigungen
#  Die Weboberfläche ist immer dabei.
#
#  Betriebsarten: docker (auch Unraid) oder nativ (systemd, Debian/Ubuntu).
#
#  Aufruf:  sudo ./install.sh            (Neuinstallation oder Menü)
#           sudo ./install.sh --dir PFAD (Installationsdaten liegen woanders)
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

PKG_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VERSION="$(cat "$PKG_DIR/VERSION" 2>/dev/null || echo dev)"
ALL_MODULES="download irc process library telegram"

# ── Ausgabe ──────────────────────────────────────────────────────────────────
if [ -t 1 ]; then B=$'\e[1m'; G=$'\e[32m'; Y=$'\e[33m'; R=$'\e[31m'; C=$'\e[36m'; N=$'\e[0m'; else B= G= Y= R= C= N=; fi
say()  { printf '%s\n' "$*"; }
info() { printf '%s➜%s %s\n' "$C" "$N" "$*"; }
ok()   { printf '%s✔%s %s\n' "$G" "$N" "$*"; }
warn() { printf '%s!%s %s\n' "$Y" "$N" "$*" >&2; }
die()  { printf '%s✘ %s%s\n' "$R" "$*" "$N" >&2; exit 1; }
head1() { printf '\n%s── %s ──%s\n' "$B" "$*" "$N"; }

# ── Eingabe ──────────────────────────────────────────────────────────────────
TTY="${INSTALL_TTY:-/dev/tty}"; { : <"$TTY"; } 2>/dev/null || TTY=/dev/stdin

# ask VAR "Frage" "Vorgabe"
ask() {
	local __v="$1" __q="$2" __d="${3-}" __a
	if [ -n "$__d" ]; then printf '%s [%s]: ' "$__q" "$__d"; else printf '%s: ' "$__q"; fi
	IFS= read -r __a <"$TTY" || true
	[ -z "$__a" ] && __a="$__d"
	printf -v "$__v" '%s' "$__a"
}

# ask_req VAR "Frage" "Vorgabe" – darf nicht leer sein
ask_req() {
	while :; do
		ask "$@"
		[ -n "${!1}" ] && return
		warn "Bitte einen Wert eingeben."
	done
}

# ask_secret VAR "Frage" – Enter behält einen vorhandenen Wert, "-" löscht ihn
ask_secret() {
	local __v="$1" __q="$2" __a __cur="${!1-}"
	if [ -n "$__cur" ]; then printf '%s [vorhanden – Enter = behalten, - = löschen]: ' "$__q"; else printf '%s: ' "$__q"; fi
	IFS= read -rs __a <"$TTY" || true
	printf '\n'
	if [ -z "$__a" ]; then __a="$__cur"; elif [ "$__a" = "-" ]; then __a=""; fi
	printf -v "$__v" '%s' "$__a"
}

# ask_yn VAR "Frage" j|n
ask_yn() {
	local __v="$1" __q="$2" __d="${3:-n}" __a __h
	[ "$__d" = j ] && __h="J/n" || __h="j/N"
	while :; do
		printf '%s [%s]: ' "$__q" "$__h"
		IFS= read -r __a <"$TTY" || true
		__a="${__a:-$__d}"
		case "${__a,,}" in
		j | ja | y | yes) printf -v "$__v" 1; return ;;
		n | nein | no) printf -v "$__v" 0; return ;;
		esac
	done
}

# choose VAR "Frage" Vorgabe-Nr Option1 Option2 …  -> VAR = gewählter Text
choose() {
	local __v="$1" __q="$2" __d="$3" __a i=1
	shift 3
	say "$__q"
	for o in "$@"; do printf '  %d) %s\n' "$i" "$o"; i=$((i + 1)); done
	while :; do
		printf 'Auswahl [%s]: ' "$__d"
		IFS= read -r __a <"$TTY" || true
		__a="${__a:-$__d}"
		if [[ "$__a" =~ ^[0-9]+$ ]] && [ "$__a" -ge 1 ] && [ "$__a" -le $# ]; then
			printf -v "$__v" '%s' "${!__a}"
			return
		fi
	done
}

# ask_num VAR "Frage" "Vorgabe" [dezimal] – Zahl erzwingen
ask_num() {
	local re='^[0-9]+$'
	[ "${4:-}" = dezimal ] && re='^[0-9]+([.,][0-9]+)?$'
	while :; do
		ask "$1" "$2" "${3-}"
		if [[ "${!1}" =~ $re ]]; then
			printf -v "$1" '%s' "${!1/,/.}"
			return
		fi
		warn "Zahl erwartet."
	done
}

is_port() { [[ "$1" =~ ^[0-9]+$ ]] && [ "$1" -ge 1 ] && [ "$1" -le 65535 ]; }
ask_port() {
	while :; do
		ask "$@"
		is_port "${!1}" && return
		warn "Port 1–65535 erwartet."
	done
}

# JSON-String
js() {
	local s="$1"
	s="${s//\\/\\\\}"; s="${s//\"/\\\"}"; s="${s//$'\t'/\\t}"; s="${s//$'\n'/\\n}"; s="${s//$'\r'/}"
	printf '"%s"' "$s"
}
# kommagetrennte Liste -> JSON-Array
jlist() {
	local IFS=, out="" x
	for x in $1; do
		x="$(printf '%s' "$x" | sed 's/^ *//;s/ *$//')"
		[ -z "$x" ] && continue
		out="$out${out:+,}$(js "$x")"
	done
	printf '[%s]' "$out"
}
b() { [ "$1" = 1 ] && printf true || printf false; }
# JSON-Liste von Strings -> "a, b" (null -> leer)
jcsv() {
	local s="$1"
	[ "$s" = null ] || [ "$s" = "[]" ] && return 0
	s="${s#[}"; s="${s%]}"; s="${s//\",\"/, }"; s="${s#\"}"; s="${s%\"}"
	printf '%s' "$s"
}

has_mod() { [[ " $MODULES " == *" $1 "* ]]; }
add_mod() { has_mod "$1" || MODULES="$(echo "$MODULES $1" | xargs)"; }
del_mod() { MODULES="$(echo " $MODULES " | sed "s/ $1 / /" | xargs)"; }

# ── Umgebung ─────────────────────────────────────────────────────────────────
[ "$(id -u)" = 0 ] || die "Bitte als root starten (sudo ./install.sh)."
case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) die "Architektur $(uname -m) wird nicht unterstützt (amd64, arm64)." ;;
esac
HOST_BIN="$PKG_DIR/bin/media-watcher-linux-$ARCH"
[ -x "$HOST_BIN" ] || chmod +x "$HOST_BIN" 2>/dev/null || true
[ -x "$HOST_BIN" ] || die "Programmdatei fehlt: $HOST_BIN"

IS_UNRAID=0; [ -f /etc/unraid-version ] && IS_UNRAID=1
HAS_SYSTEMD=0; [ -d /run/systemd/system ] && command -v systemctl >/dev/null && HAS_SYSTEMD=1
HAS_DOCKER=0; command -v docker >/dev/null && docker info >/dev/null 2>&1 && HAS_DOCKER=1
HAS_APT=0; command -v apt-get >/dev/null && HAS_APT=1

# ── Installationsdaten ───────────────────────────────────────────────────────
# install.conf: Betriebsart, Pfade, Module (keine Secrets)
# secrets.env : Passwörter/Tokens (chmod 600), daraus werden die Env-Dateien erzeugt
INST_DIR=""
CONF_VARS="MODE MODULES APPDATA CFG_DIR DL_HOST DONE_HOST DEST_HOST NAME IMAGE PORT PUID PGID TZV SVC_USER DB_MODE"
SECRET_VARS="MW_WEB_PASSWORD MW_FTP_HOST MW_FTP_PORT MW_FTP_USER MW_FTP_PASS MW_IRC_PASS MW_IRC_NICKSERV_PASS MW_IRC_FISH_KEY MW_DB_HOST MW_DB_PORT MW_DB_USER MW_DB_PASS MW_DB_NAME MW_DB_ROOT_PASS MW_PLEX_URL MW_PLEX_TOKEN MW_OMDB_KEY MW_TELEGRAM_TOKEN MW_TELEGRAM_CHAT_ID MW_FILEBOT_LICENSE"
for v in $CONF_VARS $SECRET_VARS; do printf -v "$v" '%s' ""; done

# Zeiger auf die Installationsdaten (Unraid: auf dem USB-Stick, /etc ist dort flüchtig)
POINTER=/etc/media-watcher-lite.dir
[ -d /boot/config ] && [ -f /etc/unraid-version ] && POINTER=/boot/config/media-watcher-lite.dir

find_install() {
	local d p=""
	[ -f "$POINTER" ] && p="$(cat "$POINTER")"
	for d in "${1:-}" "$p" /etc/media-watcher-lite /mnt/user/appdata/media-watcher-lite/install /opt/media-watcher-lite/install; do
		[ -n "$d" ] && [ -f "$d/install.conf" ] && { INST_DIR="$d"; return 0; }
	done
	return 1
}

save_state() {
	mkdir -p "$INST_DIR"
	chmod 700 "$INST_DIR"
	{
		echo "# media-watcher-lite – Installationsdaten (von install.sh geschrieben)"
		for v in $CONF_VARS; do printf '%s=%q\n' "$v" "${!v}"; done
	} >"$INST_DIR/install.conf"
	(
		umask 077
		{
			echo "# Secrets – nur root lesbar"
			for v in $SECRET_VARS; do printf '%s=%q\n' "$v" "${!v}"; done
		} >"$INST_DIR/secrets.env"
	)
	chmod 600 "$INST_DIR/secrets.env"
	printf '%s\n' "$INST_DIR" >"$POINTER" 2>/dev/null || true
}

load_state() {
	# shellcheck disable=SC1091
	. "$INST_DIR/install.conf"
	# shellcheck disable=SC1091
	[ -f "$INST_DIR/secrets.env" ] && . "$INST_DIR/secrets.env"
	return 0
}

CFG_FILE() { echo "$CFG_DIR/config.json"; }
mwcfg() { "$HOST_BIN" config -config "$(CFG_FILE)" "$@"; }

# Env-Datei für den Dienst schreiben (docker: KEY=wert roh, systemd: KEY="wert" escaped)
write_env() {
	local f="$INST_DIR/media-watcher.env" v val
	(
		umask 077
		: >"$f"
		for v in $SECRET_VARS; do
			[ "$v" = MW_DB_ROOT_PASS ] && continue
			val="${!v}"
			[ -z "$val" ] && continue
			if [ "$MODE" = docker ]; then
				case "$val" in *$'\n'*) warn "$v enthält einen Zeilenumbruch – übersprungen"; continue ;; esac
				printf '%s=%s\n' "$v" "$val" >>"$f"
			else
				val="${val//\\/\\\\}"; val="${val//\"/\\\"}"; val="${val//\$/\$\$}"
				printf '%s="%s"\n' "$v" "$val" >>"$f"
			fi
		done
		# Module, die aus sind, auch per Env ausschalten (Env schlägt die Oberfläche nicht –
		# nur die Schalter der Module werden hier nicht festgenagelt)
	)
	chmod 600 "$f"
}

# ── Fragen: Grundlagen ───────────────────────────────────────────────────────
ask_mode() {
	local opts=() def=1
	[ "$HAS_DOCKER" = 1 ] && opts+=("docker")
	[ "$HAS_SYSTEMD" = 1 ] && [ "$IS_UNRAID" = 0 ] && opts+=("nativ (systemd)")
	[ ${#opts[@]} = 0 ] && die "Weder Docker noch systemd gefunden – bitte Docker installieren."
	if [ ${#opts[@]} = 1 ]; then
		MODE="${opts[0]}"
	else
		choose MODE "Betriebsart?" "$def" "${opts[@]}"
	fi
	[ "$MODE" = "nativ (systemd)" ] && MODE=native
	info "Betriebsart: $MODE"
}

ask_paths() {
	head1 "Pfade"
	if [ "$MODE" = docker ]; then
		local def_app=/opt/media-watcher-lite
		[ "$IS_UNRAID" = 1 ] && def_app=/mnt/user/appdata/media-watcher-lite
		ask_req APPDATA "Ordner für Konfiguration/Daten (appdata)" "${APPDATA:-$def_app}"
		CFG_DIR="$APPDATA/config"
		INST_DIR="$APPDATA/install"
		ask_req NAME "Container-Name" "${NAME:-media-watcher-lite}"
		local def_dl=/srv/downloads; [ "$IS_UNRAID" = 1 ] && def_dl=/mnt/user/downloads
		ask_req DL_HOST "Download-Share auf dem Host (wird zu /media im Container)" "${DL_HOST:-$def_dl}"
		local dp=99 dg=100
		[ "$IS_UNRAID" = 0 ] && { dp=$(id -u nobody 2>/dev/null || echo 65534); dg=$(getent group users | cut -d: -f3); dg=${dg:-100}; }
		ask_req PUID "PUID (Besitzer der Dateien)" "${PUID:-$dp}"
		ask_req PGID "PGID" "${PGID:-$dg}"
	else
		APPDATA=/var/lib/media-watcher-lite
		CFG_DIR="$APPDATA/config"
		INST_DIR=/etc/media-watcher-lite
		NAME=media-watcher-lite
		ask_req SVC_USER "Dienst läuft als Benutzer (wird angelegt, falls nötig)" "${SVC_USER:-mediawatcher}"
		ask_req DL_HOST "Download-Ordner" "${DL_HOST:-/srv/downloads}"
	fi
	local tz; tz="$(cat /etc/timezone 2>/dev/null || readlink /etc/localtime 2>/dev/null | sed 's#.*/zoneinfo/##')"
	ask_req TZV "Zeitzone" "${TZV:-${tz:-Europe/Berlin}}"
	ask_port PORT "Port der Weboberfläche" "${PORT:-8085}"
}

# Pfade, wie das Programm sie sieht
p_media() { [ "$MODE" = docker ] && echo /media || echo "$DL_HOST"; }
p_done() { [ "$MODE" = docker ] && echo /done || echo "$DONE_HOST"; }
p_dest() { [ "$MODE" = docker ] && echo /dest || echo "$DEST_HOST"; }

ask_web() {
	head1 "Weboberfläche"
	local u login
	say "Läuft die Oberfläche nur im lokalen Netz, braucht sie keinen Login."
	ask_yn login "Login verlangen?" "$([ "$(mwcfg get web.login 2>/dev/null)" = true ] && echo j || echo n)"
	if [ "$login" = 1 ]; then
		u="$(mwcfg get web.user 2>/dev/null)"; u="${u:-admin}"
		ask WEB_USER "Benutzer" "$u"
		ask_secret MW_WEB_PASSWORD "Passwort"
		[ -n "$MW_WEB_PASSWORD" ] || say "Kein Passwort – Oberfläche bleibt ohne Login."
		mwcfg set "web.login:=true" "web.user=$WEB_USER" >/dev/null
	else
		mwcfg set "web.login:=false" >/dev/null
	fi
	mwcfg set "web.listen=:8080" >/dev/null
	[ "$MODE" = native ] && mwcfg set "web.listen=:$PORT" >/dev/null
	return 0
}

ask_modules() {
	head1 "Module"
	say "Die Weboberfläche ist immer dabei. Was soll außerdem laufen?"
	local x
	ask_yn x "  download – FTPS-Download von der Site (Filter, SFV-Prüfung)" "$(has_mod download && echo j || echo n)"
	[ "$x" = 1 ] && add_mod download || del_mod download
	if has_mod download; then
		ask_yn x "  irc      – IRC-Announces als Auslöser (sonst Polling der Site)" "$(has_mod irc && echo j || echo n)"
		[ "$x" = 1 ] && add_mod irc || del_mod irc
	else
		del_mod irc
	fi
	ask_yn x "  process  – Verarbeitung: Entpacken, Untertitel, x265, FileBot, ins LAN verschieben" "$(has_mod process && echo j || echo n)"
	[ "$x" = 1 ] && add_mod process || del_mod process
	ask_yn x "  library  – Bestand: MariaDB, IMDb-Rating/Genre, Plex-Abgleich, Dupe-Regeln" "$(has_mod library && echo j || echo n)"
	[ "$x" = 1 ] && add_mod library || del_mod library
	ask_yn x "  telegram – Benachrichtigungen per Telegram" "$(has_mod telegram && echo j || echo n)"
	[ "$x" = 1 ] && add_mod telegram || del_mod telegram
	[ -z "$MODULES" ] && warn "Kein Modul gewählt – es läuft nur die Weboberfläche."
	info "Module: ${MODULES:-keine}"
}

# ── Fragen je Modul ──────────────────────────────────────────────────────────
cfg_paths() {
	local m; m="$(p_media)"
	mwcfg set "watch_root=$m/incoming" "work_dir=$m/.media-watcher" \
		"state_file=/config/state.json" "ftp.state_file=/config/downloads.json" >/dev/null
	if [ "$MODE" = native ]; then
		mwcfg set "state_file=$CFG_DIR/state.json" "ftp.state_file=$CFG_DIR/downloads.json" >/dev/null
	fi
}

conf_download() {
	head1 "Modul download – Site"
	ask_req MW_FTP_HOST "FTP-Host" "$MW_FTP_HOST"
	ask_port MW_FTP_PORT "FTP-Port" "${MW_FTP_PORT:-21}"
	ask_req MW_FTP_USER "FTP-Benutzer" "$MW_FTP_USER"
	while :; do
		ask_secret MW_FTP_PASS "FTP-Passwort"
		[ -n "$MW_FTP_PASS" ] && break
		warn "Passwort wird gebraucht."
	done
	local tls conns archive minfree
	choose tls "Verschlüsselung?" 1 "AUTH TLS (explicit)" "keine"
	[ "$tls" = keine ] && tls=none || tls=explicit
	ask_num conns "Parallele Datenverbindungen (Site-Limit beachten)" "$(mwcfg get ftp.connections)"
	ask archive "Archiv-Pfad für Retry auf der Site (leer = keiner)" "$(mwcfg get ftp.archive_root)"
	ask_num minfree "Mindestens frei auf der Download-Platte (GB)" "$(mwcfg get ftp.min_free_gb)"
	mwcfg set ftp.enabled:=true "ftp.tls=$tls" "ftp.connections:=${conns:-1}" "ftp.archive_root=$archive" \
		"ftp.min_free_gb:=${minfree:-50}" >/dev/null || warn "Wert ungültig – bitte in der Oberfläche prüfen."

	head1 "Sections & Filter"
	say "Pro Section: Pfad auf der Site, lokaler Ordner und Filter (FTPRush-Syntax)."
	say "Leerer Site-Pfad beendet die Eingabe."
	local n cur
	n="$(mwcfg get ftp.sections | grep -o '"remote"' | wc -l)"
	if [ "$n" -gt 0 ]; then
		say "Vorhanden:"
		local o r l e
		while IFS= read -r o; do
			r="$(sed -n 's/.*"remote":"\([^"]*\)".*/\1/p' <<<"$o")"
			l="$(sed -n 's/.*"local":"\([^"]*\)".*/\1/p' <<<"$o")"
			e="$(sed -n 's/.*"enabled":\(true\|false\).*/\1/p' <<<"$o")"
			[ "$e" = false ] && e=" (aus)" || e=""
			say "   $r -> $l$e"
		done < <(mwcfg get ftp.sections | sed 's/},{/}\n{/g')
		local keep; ask_yn keep "Vorhandene Sections behalten?" "$([ "$CFG_EXISTED" = 1 ] && echo j || echo n)"
		[ "$keep" = 1 ] && { info "Sections bleiben – ändern in der Oberfläche: Einstellungen → Sections & Filter"; return; }
	fi
	local secs="" remote local filt def_f
	def_f='/(?i)(?=.*german)(?=.*202[0-9])(?=.*[._-](bluray|web)[._-])/'
	while :; do
		ask remote "Site-Pfad der Section (z. B. /MOVIE-DE-1080p)" ""
		[ -z "$remote" ] && break
		[[ "$remote" == /* ]] || remote="/$remote"
		while :; do
			ask local "  lokaler Ordner unter incoming/ (z. B. Filme, Serien)" "$(basename "$remote")"
			[[ -n "$local" && "$local" != *"/"* && "$local" != *"."* ]] && break
			warn "Bitte einen Ordnernamen ohne / und . eingeben."
		done
		local fl=""
		say "  Filter (einer pro Zeile, Enter auf leerer Zeile beendet; ohne Filter = alles):"
		[ -z "$secs" ] && say "  Beispiel: $def_f"
		while :; do
			ask filt "   Filter" ""
			[ -z "$filt" ] && break
			fl="$fl${fl:+,}$(js "$filt")"
		done
		secs="$secs${secs:+,}{\"enabled\":true,\"remote\":$(js "$remote"),\"local\":$(js "$local"),\"filters\":[${fl}]}"
		ok "Section $remote -> $local"
	done
	mwcfg set "ftp.sections:=[$secs]" >/dev/null || warn "Sections konnten nicht gespeichert werden."
	has_mod process && [ "$(mwcfg get process.enabled)" = true ] && map_locals
	[ -z "$secs" ] && warn "Keine Section eingetragen – nachholen in der Oberfläche (Einstellungen → Sections & Filter)."
	return 0
}

conf_irc() {
	head1 "Modul irc"
	local server port tls nick chans bots invite cur
	ask_req server "IRC-Server (BNC)" "$(mwcfg get irc.server)"
	ask_port port "Port" "$(mwcfg get irc.port)"
	ask_yn tls "SSL/TLS?" "$([ "$(mwcfg get irc.tls)" = true ] && echo j || echo n)"
	ask_req nick "Nick" "$(mwcfg get irc.nick)"
	cur="$(jcsv "$(mwcfg get irc.channels)")"
	ask_req chans "Channel(s), kommagetrennt (optional mit Key: \"#chan key\")" "$cur"
	cur="$(jcsv "$(mwcfg get irc.bots)")"
	ask bots "Nick(s) des Announce-Bots, kommagetrennt (leer = alle)" "$cur"
	ask_yn invite "Vor dem Join per FTP \"SITE INVITE <nick>\" schicken?" "$([ "$(mwcfg get irc.site_invite)" = true ] && echo j || echo n)"
	ask_secret MW_IRC_PASS "Server-/BNC-Passwort (leer = keins)"
	ask_secret MW_IRC_NICKSERV_PASS "NickServ-Passwort (leer = keins)"
	ask_secret MW_IRC_FISH_KEY "FiSH-Schlüssel des Channels (cbc: davor für CBC, leer = keiner)"
	mwcfg set irc.enabled:=true "irc.server=$server" "irc.port:=$port" "irc.tls:=$(b "$tls")" "irc.nick=$nick" \
		"irc.channels:=$(jlist "$chans")" "irc.bots:=$(jlist "$bots")" "irc.site_invite:=$(b "$invite")" >/dev/null ||
		warn "IRC-Werte ungültig – bitte in der Oberfläche prüfen."
}

conf_process() {
	head1 "Modul process – Ziele"
	if [ "$MODE" = docker ]; then
		local def=/srv/media; [ "$IS_UNRAID" = 1 ] && def=/mnt/remotes
		ask_req DEST_HOST "Basisordner der Ziele auf dem Host (wird zu /dest; Unraid: Unassigned-Devices-Mounts)" "${DEST_HOST:-$def}"
	else
		ask_req DEST_HOST "Basisordner der Ziele (z. B. gemountete Plex-Shares)" "${DEST_HOST:-/mnt/media}"
	fi
	local d; d="$(p_dest)"
	say "Zielordner relativ zu $DEST_HOST (FileBot legt darunter {plex} an):"
	local fm f4 se dk
	fm="$(mwcfg get profiles.movie.dest | sed "s#^$d/##")"
	f4="$(mwcfg get profiles.movie4k.dest | sed "s#^$d/##")"
	se="$(mwcfg get profiles.series.dest | sed "s#^$d/##")"
	dk="$(mwcfg get profiles.docu_series.dest | sed "s#^$d/##")"
	ask_req fm "  Filme" "${fm#/dest/}"
	ask_req f4 "  Filme 4K" "${f4#/dest/}"
	ask_req se "  Serien" "${se#/dest/}"
	ask_req dk "  Dokus" "${dk#/dest/}"
	local enc; choose enc "Encoding für Filme/Serien/Dokus (4K wird nie encodiert)?" 1 "x265 (CPU, slow, CRF 18, 10 Bit)" "nicht encodieren"
	[ "$enc" = "nicht encodieren" ] && enc=never || enc=x265
	local par; ask_num par "Parallele Encodes" "$(mwcfg get encode_workers)"
	mwcfg set process.enabled:=true \
		"profiles.movie.dest=$d/$fm" "profiles.docu_movie.dest=$d/$fm" "profiles.anime_movie.dest=$d/$fm" \
		"profiles.movie4k.dest=$d/$f4" \
		"profiles.series.dest=$d/$se" "profiles.anime_series.dest=$d/$se" \
		"profiles.docu_series.dest=$d/$dk" \
		"profiles.movie.encode.mode=$enc" "profiles.series.encode.mode=$enc" "profiles.docu_movie.encode.mode=$enc" \
		"profiles.docu_series.encode.mode=$enc" "profiles.anime_movie.encode.mode=$enc" "profiles.anime_series.encode.mode=$enc" \
		"encode_workers:=${par:-2}" >/dev/null || warn "Werte ungültig – bitte in der Oberfläche prüfen."

	map_locals

	head1 "FileBot-Lizenz"
	local lic=""
	ask lic "Pfad zur FileBot-Lizenz (.psm) auf diesem Rechner (leer = später)" ""
	if [ -n "$lic" ]; then
		if [ -f "$lic" ]; then
			install -m 640 "$lic" "$CFG_DIR/FileBot_License.psm"
			if [ "$MODE" = docker ]; then MW_FILEBOT_LICENSE=/config/FileBot_License.psm; else MW_FILEBOT_LICENSE="$CFG_DIR/FileBot_License.psm"; fi
			ok "Lizenz übernommen (wird beim Start aktiviert)"
		else
			warn "Datei nicht gefunden: $lic – später erneut über das Menü."
		fi
	fi
}

# Jeder lokale Section-Ordner braucht mit Verarbeitung ein Standard-Profil (sections in config.json)
map_locals() {
	local locals l prof known
	locals="$(mwcfg get ftp.sections | grep -o '"local":"[^"]*"' | cut -d'"' -f4 | sort -u)"
	known="$(mwcfg get sections)"
	for l in $locals; do
		[[ "$known" == *"\"$l\":"* ]] && continue
		head1 "Profil für Ordner $l"
		choose prof "Was liegt in \"$l\"? (die Erkennung aus dem Namen kann das pro Release überstimmen)" 1 \
			"movie – Filme" "movie4k – Filme 4K" "series – Serien" "docu_series – Dokus" "docu_movie – Doku-Filme"
		prof="${prof%% *}"
		mwcfg set "sections.$l=$prof" >/dev/null && ok "$l -> $prof"
	done
}

conf_nonprocess() {
	head1 "Fertige Downloads"
	say "Ohne Verarbeitung ist der Download das Ende. Nach 100 % SFV kann der Release"
	say "in einen Fertig-Ordner verschoben werden (z. B. für Sonarr/Radarr oder eine andere Verarbeitung)."
	local x; ask_yn x "Fertig-Ordner verwenden?" "$([ -n "$DONE_HOST" ] && echo j || echo n)"
	if [ "$x" = 1 ]; then
		ask_req DONE_HOST "Fertig-Ordner auf dem Host" "${DONE_HOST:-$DL_HOST/fertig}"
		mwcfg set "done_root=$(p_done)" >/dev/null
	else
		DONE_HOST=""
		mwcfg set "done_root=" >/dev/null
	fi
}

conf_library() {
	head1 "Modul library – MariaDB"
	local opts=("vorhandene MariaDB nutzen")
	if [ "$MODE" = docker ]; then opts+=("neue MariaDB als Container mitinstallieren"); elif [ "$HAS_APT" = 1 ]; then opts+=("MariaDB-Server per apt installieren"); fi
	choose DB_MODE "MariaDB?" "$([ "$DB_MODE" = new ] && echo 2 || echo 1)" "${opts[@]}"
	case "$DB_MODE" in vorhandene*) DB_MODE=existing ;; *) DB_MODE=new ;; esac
	if [ "$DB_MODE" = existing ]; then
		ask_req MW_DB_HOST "MariaDB-Host" "$MW_DB_HOST"
		ask_port MW_DB_PORT "Port" "${MW_DB_PORT:-3306}"
	else
		if [ "$MODE" = docker ]; then MW_DB_HOST="$NAME-mariadb"; else MW_DB_HOST=127.0.0.1; fi
		MW_DB_PORT=3306
	fi
	ask_req MW_DB_NAME "Datenbank" "${MW_DB_NAME:-mediawatcher}"
	ask_req MW_DB_USER "Benutzer" "${MW_DB_USER:-mediawatcher}"
	ask_secret MW_DB_PASS "Passwort des Benutzers (leer = zufällig erzeugen)"
	[ -z "$MW_DB_PASS" ] && MW_DB_PASS="$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
	if [ "$DB_MODE" = existing ]; then
		local mk; ask_yn mk "Datenbank und Benutzer jetzt anlegen? (braucht das root-Passwort der MariaDB)" n
		[ "$mk" = 1 ] && { ask_secret MW_DB_ROOT_PASS "root-Passwort der MariaDB"; DB_CREATE=1; }
	else
		[ -z "$MW_DB_ROOT_PASS" ] && MW_DB_ROOT_PASS="$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
		DB_CREATE=1
	fi

	head1 "Plex & IMDb"
	ask MW_PLEX_URL "Plex-URL (leer = kein Plex-Abgleich), z. B. http://192.168.1.10:32400" "$MW_PLEX_URL"
	[ -n "$MW_PLEX_URL" ] && ask_secret MW_PLEX_TOKEN "Plex-Token (X-Plex-Token)"
	ask_secret MW_OMDB_KEY "OMDb-API-Key (optional, Rückfall für neue Titel)"
	local rating votes
	ask_num rating "IMDb-Rating mindestens (0 = egal)" "$(mwcfg get library.min_rating)" dezimal
	ask_num votes "IMDb-Stimmen mindestens (0 = egal)" "$(mwcfg get library.min_votes)"
	mwcfg set library.enabled:=true "library.min_rating:=${rating:-0}" "library.min_votes:=${votes:-0}" \
		"library.db.host=$MW_DB_HOST" "library.db.port:=$MW_DB_PORT" "library.db.user=$MW_DB_USER" \
		"library.db.name=$MW_DB_NAME" "library.plex_url=$MW_PLEX_URL" >/dev/null ||
		warn "Werte ungültig – bitte in der Oberfläche prüfen."
}

conf_telegram() {
	head1 "Modul telegram"
	ask_secret MW_TELEGRAM_TOKEN "Bot-Token"
	ask_req MW_TELEGRAM_CHAT_ID "Chat-ID" "$MW_TELEGRAM_CHAT_ID"
	local s; ask_yn s "Auch Erfolge melden (nicht nur Fehler)?" n
	mwcfg set telegram.enabled:=true "telegram.notify_success:=$(b "$s")" >/dev/null
}

# Schalter in config.json passend zu MODULES setzen
apply_modules() {
	mwcfg set "ftp.enabled:=$(has_mod download && echo true || echo false)" \
		"irc.enabled:=$(has_mod irc && echo true || echo false)" \
		"process.enabled:=$(has_mod process && echo true || echo false)" \
		"library.enabled:=$(has_mod library && echo true || echo false)" \
		"telegram.enabled:=$(has_mod telegram && echo true || echo false)" >/dev/null
}

# Module aus einer vorhandenen config.json ableiten (z. B. nach Übernahme)
modules_from_cfg() {
	MODULES=""
	[ "$(mwcfg get ftp.enabled)" = true ] && add_mod download
	[ "$(mwcfg get irc.enabled)" = true ] && add_mod irc
	[ "$(mwcfg get process.enabled)" = true ] && add_mod process
	[ "$(mwcfg get library.enabled)" = true ] && add_mod library
	[ "$(mwcfg get telegram.enabled)" = true ] && add_mod telegram
	[ -n "$MODULES" ] || MODULES=download
}

configure_module() {
	case "$1" in
	download) conf_download ;;
	irc) conf_irc ;;
	process) conf_process ;;
	library) conf_library ;;
	telegram) conf_telegram ;;
	esac
}

# ── Installation: Abhängigkeiten ─────────────────────────────────────────────
DB_CREATE=0
CFG_EXISTED=0

native_deps() {
	if has_mod process; then
		head1 "Programme für die Verarbeitung"
		[ "$HAS_APT" = 1 ] || { warn "Kein apt – bitte unrar (oder unar), ffmpeg und FileBot selbst installieren."; return; }
		local need=()
		command -v ffmpeg >/dev/null || need+=(ffmpeg)
		command -v unrar >/dev/null || command -v unar >/dev/null || need+=(unrar)
		command -v curl >/dev/null || need+=(curl)
		if [ ${#need[@]} -gt 0 ]; then
			info "installiere: ${need[*]}"
			apt-get update -qq
			apt-get install -y -qq ffmpeg curl ca-certificates >/dev/null || warn "ffmpeg/curl konnten nicht installiert werden"
			if ! command -v unrar >/dev/null; then
				apt-get install -y -qq unrar >/dev/null 2>&1 || apt-get install -y -qq unrar-free >/dev/null 2>&1 ||
					apt-get install -y -qq unar >/dev/null 2>&1 || warn "unrar/unar nicht installierbar (bei Debian: non-free aktivieren)"
			fi
		fi
		if ! command -v filebot >/dev/null; then
			local fb; ask_yn fb "FileBot fehlt – über das offizielle FileBot-APT-Repository installieren?" j
			if [ "$fb" = 1 ]; then
				curl -fsSL https://raw.githubusercontent.com/filebot/plugins/master/installer/deb.sh | sh -xu ||
					warn "FileBot-Installation fehlgeschlagen – siehe https://www.filebot.net/linux/apt.html"
			else
				warn "Ohne FileBot startet die Verarbeitung nicht."
			fi
		fi
		command -v ffmpeg >/dev/null && command -v filebot >/dev/null && ok "Programme vorhanden"
	fi
	if has_mod library && [ "$DB_MODE" = new ]; then
		if ! command -v mariadb >/dev/null && ! command -v mysql >/dev/null; then
			info "installiere MariaDB-Server"
			apt-get update -qq && apt-get install -y -qq mariadb-server >/dev/null || die "MariaDB-Installation fehlgeschlagen"
			systemctl enable --now mariadb >/dev/null 2>&1 || true
		fi
	fi
}

sql_create() {
	printf "CREATE DATABASE IF NOT EXISTS \`%s\` CHARACTER SET utf8mb4;\n" "$MW_DB_NAME"
	printf "CREATE USER IF NOT EXISTS '%s'@'%%' IDENTIFIED BY '%s';\n" "$MW_DB_USER" "${MW_DB_PASS//\'/\'\'}"
	printf "ALTER USER '%s'@'%%' IDENTIFIED BY '%s';\n" "$MW_DB_USER" "${MW_DB_PASS//\'/\'\'}"
	printf "GRANT ALL PRIVILEGES ON \`%s\`.* TO '%s'@'%%';\nFLUSH PRIVILEGES;\n" "$MW_DB_NAME" "$MW_DB_USER"
}

db_setup() {
	has_mod library && [ "$DB_CREATE" = 1 ] || return 0
	head1 "Datenbank anlegen"
	if [ "$MODE" = native ] && [ "$DB_MODE" = new ]; then
		local cli; cli="$(command -v mariadb || command -v mysql)"
		sql_create | "$cli" -u root && ok "Datenbank $MW_DB_NAME angelegt" || warn "Anlegen fehlgeschlagen"
		MW_DB_ROOT_PASS=""
	elif [ "$MODE" = docker ] && [ "$DB_MODE" = new ]; then
		: # erledigt der MariaDB-Container über MARIADB_DATABASE/USER/PASSWORD
	else
		local cli; cli="$(command -v mariadb || command -v mysql || true)"
		if [ -n "$cli" ]; then
			sql_create | MYSQL_PWD="$MW_DB_ROOT_PASS" "$cli" -h "$MW_DB_HOST" -P "$MW_DB_PORT" -u root && ok "Datenbank angelegt" || warn "Anlegen fehlgeschlagen"
		elif [ "$HAS_DOCKER" = 1 ]; then
			info "nutze den MariaDB-Client aus dem Image mariadb:11"
			sql_create | docker run --rm -i --network host -e MYSQL_PWD="$MW_DB_ROOT_PASS" mariadb:11 \
				mariadb -h "$MW_DB_HOST" -P "$MW_DB_PORT" -u root && ok "Datenbank angelegt" || warn "Anlegen fehlgeschlagen"
		else
			warn "Kein MariaDB-Client vorhanden. Bitte diese SQL-Befehle als root ausführen:"
			sql_create
		fi
		MW_DB_ROOT_PASS=""
	fi
}

# ── Bereitstellen: nativ ─────────────────────────────────────────────────────
deploy_native() {
	head1 "Dienst einrichten (systemd)"
	if ! id "$SVC_USER" >/dev/null 2>&1; then
		useradd --system --home-dir "$APPDATA" --shell /usr/sbin/nologin "$SVC_USER" || die "Benutzer $SVC_USER nicht anlegbar"
		ok "Benutzer $SVC_USER angelegt"
	fi
	install -d -m 755 /opt/media-watcher-lite/bin
	install -m 755 "$HOST_BIN" /opt/media-watcher-lite/bin/media-watcher
	local d own=("$APPDATA" "$CFG_DIR" "$DL_HOST/incoming")
	[ -d "$DL_HOST" ] || { mkdir -p "$DL_HOST"; own+=("$DL_HOST"); }
	has_mod process && own+=("$DL_HOST/.media-watcher")
	[ -n "$DONE_HOST" ] && ! has_mod process && own+=("$DONE_HOST")
	for d in "${own[@]}"; do mkdir -p "$d"; done
	chown "$SVC_USER": "${own[@]}"
	chown -R "$SVC_USER": "$CFG_DIR"
	if ! su -s /bin/sh "$SVC_USER" -c "test -w '$DL_HOST'" 2>/dev/null && has_mod process; then
		warn "$SVC_USER darf in $DL_HOST nicht schreiben – der Arbeitsordner $DL_HOST/.media-watcher wurde angelegt, Rechte prüfen."
	fi
	if has_mod process && [ -n "$DEST_HOST" ] && [ ! -w "$DEST_HOST" ]; then
		warn "Zielordner $DEST_HOST: Schreibrechte für $SVC_USER prüfen."
	fi
	local rw="$APPDATA $DL_HOST${DONE_HOST:+ $DONE_HOST}"
	has_mod process && [ -n "$DEST_HOST" ] && rw="$rw $DEST_HOST"
	cat >/etc/systemd/system/media-watcher-lite.service <<EOF
[Unit]
Description=media-watcher-lite (Downloader / Verarbeitung)
After=network-online.target$( [ "$DB_MODE" = new ] && has_mod library && echo " mariadb.service")
Wants=network-online.target

[Service]
Type=simple
User=$SVC_USER
Group=$(id -gn "$SVC_USER")
Environment=HOME=$APPDATA
Environment=TZ=$TZV
Environment=MW_CONFIG=$CFG_DIR/config.json
EnvironmentFile=$INST_DIR/media-watcher.env
ExecStart=/opt/media-watcher-lite/bin/media-watcher
Restart=on-failure
RestartSec=10
UMask=0002
NoNewPrivileges=true
ProtectSystem=full
PrivateTmp=true
ReadWritePaths=$rw

[Install]
WantedBy=multi-user.target
EOF
	systemctl daemon-reload
	systemctl enable media-watcher-lite >/dev/null 2>&1
	systemctl restart media-watcher-lite
	sleep 2
	if systemctl is-active --quiet media-watcher-lite; then
		ok "Dienst läuft"
	else
		warn "Dienst läuft nicht – Log: journalctl -u media-watcher-lite -n 50"
	fi
}

# ── Bereitstellen: Docker ────────────────────────────────────────────────────
image_flavor() { has_mod process && echo full || echo slim; }

build_image() {
	local flavor; flavor="$(image_flavor)"
	IMAGE="media-watcher-lite:$VERSION-$flavor"
	if docker image inspect "$IMAGE" >/dev/null 2>&1 && [ "${FORCE_BUILD:-0}" = 0 ]; then
		info "Image $IMAGE vorhanden"
		return
	fi
	head1 "Docker-Image bauen ($flavor)"
	[ "$flavor" = full ] && info "mit FileBot, ffmpeg und unrar – das dauert beim ersten Mal ein paar Minuten"
	local ctx; ctx="$(mktemp -d)"
	cp "$PKG_DIR/docker/Dockerfile.$flavor" "$ctx/Dockerfile"
	cp "$PKG_DIR/bin/media-watcher-linux-$ARCH" "$ctx/media-watcher"
	cp "$PKG_DIR/src/config.example.json" "$ctx/config.example.json"
	cp "$PKG_DIR/src/assets/icon.png" "$ctx/icon.png"
	docker build -t "$IMAGE" "$ctx" || { rm -rf "$ctx"; die "Image konnte nicht gebaut werden"; }
	rm -rf "$ctx"
	ok "Image $IMAGE gebaut"
}

ensure_network() {
	docker network inspect "$NAME-net" >/dev/null 2>&1 || docker network create "$NAME-net" >/dev/null
}

deploy_mariadb_container() {
	has_mod library && [ "$DB_MODE" = new ] || return 0
	ensure_network
	if docker container inspect "$NAME-mariadb" >/dev/null 2>&1; then
		info "MariaDB-Container $NAME-mariadb vorhanden"
		docker start "$NAME-mariadb" >/dev/null 2>&1 || true
		return
	fi
	head1 "MariaDB-Container"
	mkdir -p "$APPDATA/mariadb"
	docker run -d --name "$NAME-mariadb" --restart unless-stopped --network "$NAME-net" \
		-e TZ="$TZV" -e MARIADB_ROOT_PASSWORD="$MW_DB_ROOT_PASS" -e MARIADB_DATABASE="$MW_DB_NAME" \
		-e MARIADB_USER="$MW_DB_USER" -e MARIADB_PASSWORD="$MW_DB_PASS" \
		-v "$APPDATA/mariadb:/var/lib/mysql" mariadb:11 >/dev/null || die "MariaDB-Container konnte nicht gestartet werden"
	ok "MariaDB läuft als $NAME-mariadb (Daten: $APPDATA/mariadb)"
}

deploy_docker() {
	build_image
	deploy_mariadb_container
	head1 "Container starten"
	mkdir -p "$CFG_DIR" "$APPDATA/filebot" "$DL_HOST/incoming"
	[ -n "$DONE_HOST" ] && mkdir -p "$DONE_HOST"
	chown -R "$PUID:$PGID" "$CFG_DIR" "$APPDATA/filebot"
	chown "$PUID:$PGID" "$DL_HOST/incoming" ${DONE_HOST:+"$DONE_HOST"} 2>/dev/null || true
	docker rm -f "$NAME" >/dev/null 2>&1 || true
	local args=(run -d --name "$NAME" --restart unless-stopped -p "$PORT:8080"
		-e TZ="$TZV" -e MW_CONFIG=/config/config.json --env-file "$INST_DIR/media-watcher.env"
		-v "$CFG_DIR:/config" -v "$DL_HOST:/media"
		--label "net.unraid.docker.webui=http://[IP]:[PORT:8080]/"
		--label "net.unraid.docker.icon=https://raw.githubusercontent.com/zer0de-r00tSec/zer0s-media-watcher-lite/main/assets/icon.png")
	[ -n "$DONE_HOST" ] && ! has_mod process && args+=(-v "$DONE_HOST:/done")
	if has_mod process; then
		args+=(-e PUID="$PUID" -e PGID="$PGID" -v "$APPDATA/filebot:/data")
		[ -n "$DEST_HOST" ] && args+=(-v "$DEST_HOST:/dest:rw,slave")
	else
		args+=(--user "$PUID:$PGID")
	fi
	if has_mod library && [ "$DB_MODE" = new ]; then args+=(--network "$NAME-net"); fi
	args+=("$IMAGE")
	docker "${args[@]}" >/dev/null || die "Container konnte nicht gestartet werden"
	sleep 3
	if [ "$(docker inspect -f '{{.State.Running}}' "$NAME" 2>/dev/null)" = true ]; then
		ok "Container $NAME läuft"
	else
		warn "Container läuft nicht – Log: docker logs $NAME"
	fi
}

deploy() {
	write_env
	if [ "$MODE" = docker ]; then deploy_docker; else deploy_native; fi
}

# ── Prüfen & Zusammenfassung ─────────────────────────────────────────────────
check_config() {
	local out
	if out="$(set -a; . "$INST_DIR/secrets.env"; set +a; mwcfg check 2>&1)"; then
		ok "Konfiguration geprüft"
		printf '%s\n' "$out" | grep '^Hinweis' | sed 's/^/  /' || true
	else
		warn "Konfiguration hat Fehler:"
		printf '%s\n' "$out" | sed 's/^/  /'
		local x; ask_yn x "Trotzdem starten? (Der Dienst beendet sich dann sofort wieder – besser: Einstellungen neu abfragen)" n
		if [ "$x" = 0 ]; then
			save_state
			say "Nichts gestartet. Einstellungen korrigieren: sudo $PKG_DIR/install.sh  (oder $(CFG_FILE) bearbeiten)"
			exit 1
		fi
	fi
}

summary() {
	local ip
	ip="$(ip route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}' | head -1)"
	head1 "Fertig"
	say "  Weboberfläche: ${B}http://${ip:-<server>}:$PORT/${N}"
	say "  Module:        ${MODULES:-keine}"
	say "  Konfiguration: $(CFG_FILE)"
	say "  Install-Daten: $INST_DIR (Secrets nur für root lesbar)"
	[ "$(mwcfg get dry_run)" = true ] && say "  ${Y}DRY-RUN ist an${N} – es wird nichts geladen/verändert. Ausschalten: Einstellungen → Ablauf."
	if [ "$MODE" = docker ]; then say "  Log:           docker logs -f $NAME"; else say "  Log:           journalctl -u media-watcher-lite -f"; fi
	say "  Module später ändern: sudo $PKG_DIR/install.sh"
}

# ── Abläufe ──────────────────────────────────────────────────────────────────
adopt_old() {
	# alte Unraid-Template-Installation (media-watcher) übernehmen?
	local old=/mnt/user/appdata/media-watcher
	[ "$MODE" = docker ] && [ -f "$old/config.json" ] && [ ! -f "$(CFG_FILE)" ] || return 0
	local x; ask_yn x "Vorhandene media-watcher-Konfiguration in $old übernehmen (config, Status, Lizenz)?" j
	[ "$x" = 1 ] || return 0
	mkdir -p "$CFG_DIR"
	local f
	for f in config.json state.json downloads.json FileBot_License.psm .filebot-license.sha256; do
		[ -f "$old/$f" ] && cp -p "$old/$f" "$CFG_DIR/$f"
	done
	ok "übernommen"
	if docker container inspect media-watcher >/dev/null 2>&1; then
		ask_yn x "Alten Container \"media-watcher\" stoppen (sonst laden beide)?" j
		[ "$x" = 1 ] && docker stop media-watcher >/dev/null && docker update --restart=no media-watcher >/dev/null && ok "alter Container gestoppt (nicht gelöscht)"
	fi
}

fresh_install() {
	head1 "media-watcher-lite $VERSION – Neuinstallation"
	ask_mode
	ask_paths
	MODULES="download"
	mkdir -p "$CFG_DIR"
	adopt_old
	if [ -f "$(CFG_FILE)" ]; then
		CFG_EXISTED=1
		modules_from_cfg
		info "vorhandene config.json gefunden – Module daraus: $MODULES"
	fi
	mwcfg init || die "config.json nicht anlegbar"
	cfg_paths
	ask_modules
	ask_web
	local m
	for m in $MODULES; do configure_module "$m"; done
	has_mod process || conf_nonprocess
	apply_modules
	local dry; ask_yn dry "Mit Dry-Run starten (nur anzeigen, nichts laden)? Empfohlen für den ersten Lauf" j
	mwcfg set "dry_run:=$(b "$dry")" >/dev/null
	save_state
	[ "$MODE" = native ] && native_deps
	db_setup
	save_state
	check_config
	deploy
	summary
}

menu_modules() {
	local before="$MODULES" m
	ask_modules
	for m in $MODULES; do
		[[ " $before " == *" $m "* ]] && continue
		configure_module "$m"
	done
	if ! has_mod process; then
		[[ " $before " == *" process "* ]] && info "Verarbeitung aus – fertige Downloads bleiben liegen bzw. gehen in den Fertig-Ordner."
		conf_nonprocess
	fi
	apply_modules
	save_state
	[ "$MODE" = native ] && native_deps
	db_setup
	save_state
	check_config
	deploy
	summary
}

menu_settings() {
	local mods=(Weboberfläche $MODULES Port)
	local m; choose m "Welche Einstellungen neu abfragen?" 1 "${mods[@]}"
	case "$m" in
	Weboberfläche) ask_web ;;
	Port) ask_port PORT "Port der Weboberfläche" "$PORT"; [ "$MODE" = native ] && mwcfg set "web.listen=:$PORT" >/dev/null ;;
	*) configure_module "$m" ;;
	esac
	save_state
	db_setup
	save_state
	check_config
	deploy
	summary
}

do_update() {
	head1 "Aktualisieren auf $VERSION"
	FORCE_BUILD=1
	write_env
	if [ "$MODE" = docker ]; then deploy_docker; else
		install -m 755 "$HOST_BIN" /opt/media-watcher-lite/bin/media-watcher
		systemctl restart media-watcher-lite && ok "neu gestartet"
	fi
}

do_status() {
	head1 "Status"
	say "  Betriebsart: $MODE · Module: ${MODULES:-keine} · Port: $PORT"
	if [ "$MODE" = docker ]; then
		docker ps -a --filter "name=^$NAME" --format '  {{.Names}}: {{.Status}} ({{.Image}})'
		docker logs --tail 15 "$NAME" 2>&1 | sed 's/^/  │ /'
	else
		systemctl --no-pager status media-watcher-lite | head -5 | sed 's/^/  /'
		journalctl -u media-watcher-lite -n 15 --no-pager 2>/dev/null | sed 's/^/  │ /'
	fi
}

do_uninstall() {
	head1 "Deinstallieren"
	local x; ask_yn x "Dienst/Container wirklich entfernen?" n
	[ "$x" = 1 ] || return
	if [ "$MODE" = docker ]; then
		docker rm -f "$NAME" >/dev/null 2>&1 && ok "Container entfernt"
		if docker container inspect "$NAME-mariadb" >/dev/null 2>&1; then
			ask_yn x "Auch den MariaDB-Container $NAME-mariadb entfernen? (Daten in $APPDATA/mariadb bleiben)" n
			[ "$x" = 1 ] && docker rm -f "$NAME-mariadb" >/dev/null && ok "MariaDB-Container entfernt"
		fi
		docker network rm "$NAME-net" >/dev/null 2>&1 || true
		docker images --format '{{.Repository}}:{{.Tag}}' | grep '^media-watcher-lite:' | xargs -r docker rmi >/dev/null 2>&1 || true
	else
		systemctl disable --now media-watcher-lite >/dev/null 2>&1
		rm -f /etc/systemd/system/media-watcher-lite.service
		systemctl daemon-reload
		rm -rf /opt/media-watcher-lite
		ok "Dienst entfernt"
	fi
	ask_yn x "Konfiguration, Status und Secrets löschen ($CFG_DIR, $INST_DIR)? Downloads bleiben." n
	if [ "$x" = 1 ]; then
		rm -rf "$CFG_DIR" "$INST_DIR"
		[ "$MODE" = native ] && rm -rf "$APPDATA"
		ok "gelöscht"
	else
		info "Konfiguration bleibt – eine Neuinstallation übernimmt sie."
	fi
	exit 0
}

main_menu() {
	load_state
	CFG_DIR="${CFG_DIR:-$APPDATA/config}"
	while :; do
		head1 "media-watcher-lite $VERSION – installiert ($MODE, Module: ${MODULES:-keine})"
		local a
		choose a "Was möchtest du tun?" 1 "Module hinzufügen/entfernen" "Einstellungen eines Moduls neu abfragen" \
			"Aktualisieren (Programm/Image neu, Einstellungen bleiben)" "Status anzeigen" "Deinstallieren" "Beenden"
		case "$a" in
		Module*) menu_modules ;;
		Einstellungen*) menu_settings ;;
		Aktualisieren*) do_update ;;
		Status*) do_status ;;
		Deinstallieren) do_uninstall ;;
		Beenden) exit 0 ;;
		esac
	done
}

# ── Start ────────────────────────────────────────────────────────────────────
ARG_DIR=""
while [ $# -gt 0 ]; do
	case "$1" in
	--dir) ARG_DIR="${2:-}"; shift 2 ;;
	-h | --help) sed -n '2,20p' "$0"; exit 0 ;;
	*) die "unbekannte Option: $1" ;;
	esac
done

if find_install "$ARG_DIR"; then
	main_menu
else
	fresh_install
fi
