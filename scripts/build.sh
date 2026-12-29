#!/usr/bin/env bash
# Cross-compile ostio into dist/. To use the local-binary Dockerfile of `ostio deploy`, copy dist/ostio-linux next to your .act file.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p dist
export CGO_ENABLED=0
GOOS=windows GOARCH=amd64 go build -o dist/ostio.exe ./cmd/ostio
GOOS=linux GOARCH=amd64 go build -o dist/ostio-linux ./cmd/ostio
GOOS=darwin GOARCH=arm64 go build -o dist/ostio-darwin-arm64 ./cmd/ostio
ls -l dist
