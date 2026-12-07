#!/bin/sh
# full-package layout (source/ next to server/) -> outputs next to the source folder; otherwise ./dist
cd "$(dirname "$0")" || exit 1
export CGO_ENABLED=0
OUT=dist; [ -d ../server ] && OUT=..
mkdir -p "$OUT/server"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H=windowsgui -s -w" -o "$OUT/Juni optimizer.exe" . || exit 1
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$OUT/server/JuniKeyServer.exe" ./cmd/keyserver || exit 1
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$OUT/server/JuniKeyServer-linux-amd64" ./cmd/keyserver || exit 1
echo "BUILD OK -> $OUT"
