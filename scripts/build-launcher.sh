#!/bin/sh
# Builds the phoenix launcher for every platform served by /launcher/ into <out-dir>
# (deploy to <server static dir>/launcher/).
set -eu
out="${1:?usage: build-launcher.sh <out-dir>}"
mkdir -p "$out"
for os in darwin linux; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "$out/phoenix-$os-$arch" ./cmd/phoenix
  done
done
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "$out/phoenix-windows-$arch.exe" ./cmd/phoenix
done
ls -la "$out"
