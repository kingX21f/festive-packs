#!/bin/sh
# Builds dist/EchoChristmasLobby.exe (Windows, no console window for the hourly task).
set -e
cd "$(dirname "$0")"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../dist/EchoChristmasLobby.exe .
grep -o 'appVersion = "[^"]*"' main.go | cut -d'"' -f2 > ../dist/installer-version.txt
echo "built dist/EchoChristmasLobby.exe $(cat ../dist/installer-version.txt)"
