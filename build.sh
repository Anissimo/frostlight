#!/bin/bash
# Сборка под Mac (Apple Silicon и Intel) и Windows. Использование: ./build.sh <URL pack.json>
set -euo pipefail
cd "$(dirname "$0")"
URL="${1:?укажи URL pack.json}"
FLAGS="-s -w -X main.manifestURL=$URL"
rm -rf build && mkdir -p build

go test ./...

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$FLAGS -H=windowsgui" -o build/Frostlight-Setup.exe .

for arch in arm64 amd64; do
  CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -ldflags "$FLAGS" -o "build/mac-$arch" .
done
APP="build/Frostlight Setup.app"
mkdir -p "$APP/Contents/MacOS"
lipo -create -output "$APP/Contents/MacOS/Frostlight" build/mac-arm64 build/mac-amd64
rm build/mac-arm64 build/mac-amd64
cat > "$APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Frostlight</string>
<key>CFBundleIdentifier</key><string>smp.frostlight.setup</string>
<key>CFBundleName</key><string>Frostlight Setup</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSUIElement</key><true/>
</dict></plist>
PLIST
codesign --force --sign - "$APP"
ditto -c -k --keepParent "$APP" build/Frostlight-Setup-Mac.zip
ls -lh build
