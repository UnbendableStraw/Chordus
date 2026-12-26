#!/bin/bash
# Rebuilds Chordus.app from this folder. Needs Go 1.24 or newer (brew install go).
set -e
cd "$(dirname "$0")"
go test .
go build -trimpath -ldflags "-s -w" -o ../Chordus.app/Contents/MacOS/Chordus .
codesign --force --deep -s - ../Chordus.app
echo "Built Chordus.app"
