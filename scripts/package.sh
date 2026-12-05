#!/usr/bin/env bash
# Baut das Installationspaket dist/media-watcher-lite-<VERSION>.zip:
#   install.sh, README.md, VERSION, bin/ (amd64 + arm64), docker/, src/ (Stand HEAD)
# Aufruf aus dem Repo: scripts/package.sh [VERSION]   (Standard: Inhalt von VERSION)
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION="${1:-$(cat VERSION)}"
NAME="media-watcher-lite-$VERSION"
OUT="dist/$NAME"
rm -rf "$OUT" "dist/$NAME.zip"
mkdir -p "$OUT/bin" "$OUT/src"
for arch in amd64 arm64; do
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
		-ldflags="-s -w -X main.version=$VERSION" -o "$OUT/bin/media-watcher-linux-$arch" ./cmd/media-watcher
done
cp installer/install.sh "$OUT/install.sh"
chmod +x "$OUT/install.sh" "$OUT"/bin/*
cp -r installer/docker "$OUT/docker"
sed "s/@VERSION@/$VERSION/g" installer/README.md >"$OUT/README.md"
printf '%s\n' "$VERSION" >"$OUT/VERSION"
git archive HEAD | tar -x -C "$OUT/src"
rm -rf "$OUT/src/installer" "$OUT/src/scripts" "$OUT/src/.github"
(cd dist && zip -qr -X "$NAME.zip" "$NAME")
echo "dist/$NAME.zip"
