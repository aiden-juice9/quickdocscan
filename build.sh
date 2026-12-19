#!/usr/bin/env bash
# Builds into bin/:
#   quickdocscan.exe   no console window, for autostart and the Start menu
#   quickdocscanc.exe  with console, for probe and diagnostics
# With "release" as first argument it also writes into dist/:
#   QuickDocumentScan-Setup.exe  the same program under the installer name
#   quickdocscan-portable.zip    both programs
#   SHA256SUMS.txt
set -euo pipefail
cd "$(dirname "$0")"
[ -f ./env.sh ] && source ./env.sh
ver="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
mkdir -p bin
go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=$ver" -o bin/quickdocscan.exe ./cmd/quickdocscan
go build -trimpath -ldflags "-s -w -X main.version=$ver" -o bin/quickdocscanc.exe ./cmd/quickdocscan
ls -la bin/

if [ "${1:-}" = "release" ]; then
  rm -rf dist
  mkdir -p dist
  cp bin/quickdocscan.exe dist/QuickDocumentScan-Setup.exe
  (cd bin && zip -q -9 ../dist/quickdocscan-portable.zip quickdocscan.exe quickdocscanc.exe) ||
    powershell.exe -NoProfile -Command "Compress-Archive -Path bin/quickdocscan.exe,bin/quickdocscanc.exe -DestinationPath dist/quickdocscan-portable.zip -Force"
  (cd dist && sha256sum QuickDocumentScan-Setup.exe quickdocscan-portable.zip > SHA256SUMS.txt)
  ls -la dist/
fi
