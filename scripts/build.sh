#!/usr/bin/env sh
set -eu

if [ -f "web/package.json" ] && command -v npm >/dev/null 2>&1; then
  (
    cd web
    if [ ! -d "node_modules" ]; then
      if [ -f "package-lock.json" ]; then
        npm ci
      else
        npm install
      fi
    fi
    npm run build
  )
fi

mkdir -p dist
go test ./...
go vet ./...
go build -trimpath -ldflags "-s -w" -o dist/localbridge ./cmd/localbridge
