#!/usr/bin/env bash
# Cross-compile actum into dist/. To use the local-binary Dockerfile of `actum deploy`, copy dist/actum-linux next to your .act file.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p dist
export CGO_ENABLED=0
GOOS=windows GOARCH=amd64 go build -o dist/actum.exe ./cmd/actum
GOOS=linux GOARCH=amd64 go build -o dist/actum-linux ./cmd/actum
GOOS=darwin GOARCH=arm64 go build -o dist/actum-darwin-arm64 ./cmd/actum
ls -l dist
