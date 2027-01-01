#!/bin/bash
# Builds PeerDrop for the Mac App Store and packs it in a .pkg, which the
# Transporter app uploads to App Store Connect.
#
#   ./package_mac_appstore.sh BUILD_NUMBER PROFILE
#
# BUILD_NUMBER must be higher than in every earlier upload of this version.
# PROFILE is the "Mac App Store Connect" provisioning profile of the app.
# The keychain needs an "Apple Distribution" and a "Mac Installer
# Distribution" certificate.
#
# To try the app in the sandbox without them, this builds PeerDrop.app only,
# under another app ID: TEST=1 ./package_mac_appstore.sh
set -euo pipefail
cd "$(dirname "$0")"

WAILS="${WAILS:-wails}" # set this to use another Wails CLI
TEST="${TEST:-}"
BUILD="${1:-1}"
PROFILE="${2:-}"
VERSION="$(plutil -extract info.productVersion raw wails.json)"
ENTITLEMENTS="build/darwin/appstore.entitlements"
OUT="build/release"

fail() {
    echo "$1"
    exit 1
}

# identity NAMES... prints the first certificate with one of these names.
identity() {
    local name found
    for name in "$@"; do
        found="$(security find-identity -v | awk -v n="\"$name: " 'index($0, n) {print $2; exit}')"
        if [ -n "$found" ]; then
            echo "$found"
            return
        fi
    done
}

want="$(awk '$1 == "github.com/wailsapp/wails/v2" {print $2}' go.mod)"
"$WAILS" version | grep -xF "$want" >/dev/null ||
    fail "Wails $want is needed: go install github.com/wailsapp/wails/v2/cmd/wails@$want"

if [ -n "$TEST" ]; then
    APP_CERT="$(identity "Developer ID Application" "Apple Development")"
    APP_CERT="${APP_CERT:--}"
else
    [[ "$BUILD" =~ ^[0-9]+$ ]] || fail "The build number has to be a whole number."
    [ -f "$PROFILE" ] || fail "Usage: $0 BUILD_NUMBER PROFILE"
    APP_CERT="$(identity "Apple Distribution" "3rd Party Mac Developer Application")"
    [ -n "$APP_CERT" ] || fail "There is no Apple Distribution certificate in the keychain."
    PKG_CERT="$(identity "3rd Party Mac Developer Installer" "Mac Installer Distribution")"
    [ -n "$PKG_CERT" ] || fail "There is no Mac Installer Distribution certificate in the keychain."
fi

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
APP="$WORK/PeerDrop.app"
PLIST="$APP/Contents/Info.plist"

"$WAILS" build -platform darwin/universal -trimpath
ditto build/bin/peerdropApp.app "$APP"
plutil -replace CFBundleVersion -string "$BUILD" "$PLIST"

# The store wants an icon with every size up to 1024 pixels.
ICONS="$WORK/icon.iconset"
mkdir "$ICONS"
sips -Z 1024 build/appicon.png --out "$WORK/icon.png" >/dev/null
sips --padToHeightWidth 1024 1024 "$WORK/icon.png" >/dev/null
for size in 16 32 128 256 512; do
    sips -z $size $size "$WORK/icon.png" --out "$ICONS/icon_${size}x${size}.png" >/dev/null
    sips -z $((size * 2)) $((size * 2)) "$WORK/icon.png" --out "$ICONS/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$ICONS" -o "$APP/Contents/Resources/iconfile.icns"

cp "$ENTITLEMENTS" "$WORK/entitlements"
if [ -n "$TEST" ]; then
    plutil -replace CFBundleIdentifier -string "$(plutil -extract CFBundleIdentifier raw "$PLIST").sandboxtest" "$PLIST"
else
    # The signature has to name the app and team that the profile is for.
    security cms -D -i "$PROFILE" -o "$WORK/profile.plist"
    APP_ID="$(/usr/libexec/PlistBuddy -c "Print :Entitlements:com.apple.application-identifier" "$WORK/profile.plist")"
    TEAM_ID="$(/usr/libexec/PlistBuddy -c "Print :Entitlements:com.apple.developer.team-identifier" "$WORK/profile.plist")"
    [ "$APP_ID" = "$TEAM_ID.$(plutil -extract CFBundleIdentifier raw "$PLIST")" ] ||
        fail "The profile is for another app: $APP_ID"
    /usr/libexec/PlistBuddy \
        -c "Add :com.apple.application-identifier string $APP_ID" \
        -c "Add :com.apple.developer.team-identifier string $TEAM_ID" "$WORK/entitlements"
    cp "$PROFILE" "$APP/Contents/embedded.provisionprofile"
fi

xattr -cr "$APP" # the store refuses files that are marked as downloaded
codesign --force --options runtime --entitlements "$WORK/entitlements" --sign "$APP_CERT" "$APP"
codesign --verify --strict "$APP"

mkdir -p "$OUT"
if [ -n "$TEST" ]; then
    rm -rf "$OUT/PeerDrop-sandbox-test.app"
    ditto "$APP" "$OUT/PeerDrop-sandbox-test.app"
    echo "Created $OUT/PeerDrop-sandbox-test.app"
    exit
fi
PKG="$OUT/PeerDrop-$VERSION-$BUILD-appstore.pkg"
productbuild --component "$APP" /Applications --sign "$PKG_CERT" "$WORK/PeerDrop.pkg"
pkgutil --check-signature "$WORK/PeerDrop.pkg" >/dev/null
mv -f "$WORK/PeerDrop.pkg" "$PKG"
echo "Created $PKG"
echo "Upload it with the Transporter app."
