#!/bin/bash
# Builds PeerDrop for Intel and Apple Silicon and packs it in a disk image.
# The version comes from wails.json. An optional label is added to the file
# name: ./package_mac.sh beta.1
set -euo pipefail
cd "$(dirname "$0")"

WAILS="${WAILS:-wails}" # set this to use another Wails CLI
VERSION="$(plutil -extract info.productVersion raw wails.json)${1:+-$1}"
OUT="build/release"
DMG="$OUT/PeerDrop-$VERSION-mac.dmg"

want="$(awk '$1 == "github.com/wailsapp/wails/v2" {print $2}' go.mod)"
if ! "$WAILS" version | grep -qxF "$want"; then
    echo "Wails $want is needed. Install it with:"
    echo "  go install github.com/wailsapp/wails/v2/cmd/wails@$want"
    exit 1
fi

"$WAILS" build -platform darwin/universal -trimpath

mkdir -p "$OUT"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
APP="$STAGE/PeerDrop.app"
ditto build/bin/peerdropApp.app "$APP"
ln -s /Applications "$STAGE/Applications"

# Without an Apple Developer ID this is an ad hoc signature: it seals the app
# under its own identifier, but users still have to allow it once in System
# Settings. Unsealed, macOS may call a downloaded app damaged.
codesign --force --sign - "$APP"
codesign --verify --strict "$APP"

hdiutil create -quiet -volname PeerDrop -srcfolder "$STAGE" -format UDZO -ov "$DMG"
hdiutil verify -quiet "$DMG"
(cd "$OUT" && shasum -a 256 "$(basename "$DMG")")
echo "Created $DMG"
