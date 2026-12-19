#!/usr/bin/env bash
# Baut beide Programme nach bin/:
#   quickdocscan.exe   ohne Konsolenfenster, für Autostart und Startmenü
#   quickdocscanc.exe  mit Konsole, für probe und Fehlersuche
set -euo pipefail
cd "$(dirname "$0")"
source ./env.sh
ver="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
mkdir -p bin
go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=$ver" -o bin/quickdocscan.exe ./cmd/quickdocscan
go build -trimpath -ldflags "-s -w -X main.version=$ver" -o bin/quickdocscanc.exe ./cmd/quickdocscan
ls -la bin/
