#!/bin/bash
# Builds PeerDrop for Intel and Apple Silicon and packs it in a disk image.
# The version comes from wails.json. An optional label is added to the file
# name: ./package_mac.sh beta.1
#
# The app is signed with the Developer ID Application certificate in the
# keychain and notarized by Apple. That needs a login saved once with
#   xcrun notarytool store-credentials peerdrop-notary
# To try the packaging without them: UNSIGNED=1 ./package_mac.sh test
set -euo pipefail
cd "$(dirname "$0")"

WAILS="${WAILS:-wails}" # set this to use another Wails CLI
NOTARY_PROFILE="${NOTARY_PROFILE:-peerdrop-notary}"
UNSIGNED="${UNSIGNED:-}"
VERSION="$(plutil -extract info.productVersion raw wails.json)${1:+-$1}"
OUT="build/release"
DMG="$OUT/PeerDrop-$VERSION-mac${UNSIGNED:+-unsigned}.dmg"

want="$(awk '$1 == "github.com/wailsapp/wails/v2" {print $2}' go.mod)"
if ! "$WAILS" version | grep -qxF "$want"; then
    echo "Wails $want is needed. Install it with:"
    echo "  go install github.com/wailsapp/wails/v2/cmd/wails@$want"
    exit 1
fi

if [ -n "$UNSIGNED" ]; then
    IDENTITY="-"
else
    IDENTITY="$(security find-identity -v -p codesigning | awk '/"Developer ID Application: / {print $2; exit}')"
    if [ -z "$IDENTITY" ]; then
        echo "There is no Developer ID Application certificate with its private key in the keychain."
        exit 1
    fi
    if ! xcrun notarytool history --keychain-profile "$NOTARY_PROFILE" >/dev/null; then
        echo "The notary login '$NOTARY_PROFILE' does not work."
        exit 1
    fi
fi

sign() {
    if [ -n "$UNSIGNED" ]; then
        codesign --force --sign - "$@"
    else
        codesign --force --timestamp --sign "$IDENTITY" "$@"
    fi
}

# notarize FILE sends a file to Apple and waits, usually for a few minutes.
notarize() {
    local result id status
    echo "Notarizing $(basename "$1")..."
    result="$(xcrun notarytool submit "$1" --keychain-profile "$NOTARY_PROFILE" --wait --output-format json || true)"
    id="$(plutil -extract id raw -o - - <<<"$result" 2>/dev/null || true)"
    status="$(plutil -extract status raw -o - - <<<"$result" 2>/dev/null || true)"
    if [ "$status" != "Accepted" ]; then
        echo "Apple did not accept it: ${status:-$result}"
        [ -z "$id" ] || xcrun notarytool log "$id" --keychain-profile "$NOTARY_PROFILE" || true
        exit 1
    fi
}

"$WAILS" build -platform darwin/universal -trimpath

mkdir -p "$OUT"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
mkdir "$WORK/image"
APP="$WORK/image/PeerDrop.app"
ditto build/bin/peerdropApp.app "$APP"
ln -s /Applications "$WORK/image/Applications"

# Notarization needs the hardened runtime.
sign --options runtime "$APP"
codesign --verify --strict "$APP"
if [ -z "$UNSIGNED" ]; then
    # The app gets its own ticket, so that it also opens without internet.
    ditto -c -k --keepParent "$APP" "$WORK/PeerDrop.zip"
    notarize "$WORK/PeerDrop.zip"
    xcrun stapler staple -q "$APP"
fi

# Work on a temporary name, so that a failure leaves no half-finished image.
hdiutil create -quiet -volname PeerDrop -srcfolder "$WORK/image" -format UDZO "$WORK/PeerDrop.dmg"
sign "$WORK/PeerDrop.dmg"
if [ -z "$UNSIGNED" ]; then
    notarize "$WORK/PeerDrop.dmg"
    xcrun stapler staple -q "$WORK/PeerDrop.dmg"
    spctl --assess --type execute "$APP"
    spctl --assess --type open --context context:primary-signature "$WORK/PeerDrop.dmg"
fi
hdiutil verify -quiet "$WORK/PeerDrop.dmg"
mv -f "$WORK/PeerDrop.dmg" "$DMG"
(cd "$OUT" && shasum -a 256 "$(basename "$DMG")")
echo "Created $DMG"
