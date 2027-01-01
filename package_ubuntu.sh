#!/bin/bash
# Builds PeerDrop and packs it in a .deb. Run it on Ubuntu 22.04 or later.
# The version comes from wails.json. An optional label marks a test version:
# ./package_ubuntu.sh beta.1
#
# The package is for the processor of this computer, and for this Ubuntu
# version or newer. Build on the oldest Ubuntu that should be supported.
set -euo pipefail
cd "$(dirname "$0")"

WAILS="${WAILS:-wails}" # set this to use another Wails CLI
MAINTAINER="Maruf Hasan <marufhasan212@gmail.com>"
OUT="build/release"

fail() {
    echo "$1"
    exit 1
}

for tool in go node npm gcc pkg-config objdump dpkg-deb; do
    command -v "$tool" >/dev/null || fail "$tool is missing. See \"Making a release\" in docs/development-guide.md."
done
pkg-config --exists gtk+-3.0 webkit2gtk-4.1 ||
    fail "Libraries are missing. Install them with: sudo apt install libgtk-3-dev libwebkit2gtk-4.1-dev"
want="$(awk '$1 == "github.com/wailsapp/wails/v2" {print $2}' go.mod)"
if ! "$WAILS" version 2>/dev/null | grep -xF "$want" >/dev/null; then
    echo "Wails $want is needed. Install it with:"
    echo "  go install github.com/wailsapp/wails/v2/cmd/wails@$want"
    fail "If it is installed, add it to the path: export PATH=\"\$PATH:\$(go env GOPATH)/bin\""
fi

BASE="$(node -p 'require("./wails.json").info.productVersion')"
ARCH="$(dpkg --print-architecture)"
# The ~ makes apt treat a beta as older than the final version. It is not in
# the file name, because GitHub changes it there.
VERSION="$BASE${1:+~$1}"
DEB="$OUT/PeerDrop-$BASE${1:+-$1}-linux-$ARCH.deb"

"$WAILS" build -tags webkit2_41 -trimpath

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
ROOT="$WORK/root"
install -Dm755 build/bin/peerdropApp "$ROOT/usr/bin/peerdrop"
install -Dm644 build/appicon.png "$ROOT/usr/share/pixmaps/peerdrop.png"
install -d "$ROOT/DEBIAN" "$ROOT/usr/share/applications"

cat >"$ROOT/usr/share/applications/peerdrop.desktop" <<EOF
[Desktop Entry]
Name=PeerDrop
Comment=Send files to devices on your network
Exec=/usr/bin/peerdrop
Icon=peerdrop
Type=Application
Terminal=false
Categories=Network;FileTransfer;
EOF

# Without the right libc version, the app would install but not start.
LIBC="$(objdump -T "$ROOT/usr/bin/peerdrop" | grep -o 'GLIBC_[0-9.]*' | sort -uV | tail -n 1)"
cat >"$ROOT/DEBIAN/control" <<EOF
Package: peerdrop
Version: $VERSION
Section: utils
Priority: optional
Architecture: $ARCH
Installed-Size: $(du -sk "$ROOT/usr" | cut -f1)
Maintainer: $MAINTAINER
Homepage: https://github.com/Maruf-Hasan1789/peerdrop
Depends: libc6 (>= ${LIBC#GLIBC_}), libgtk-3-0, libwebkit2gtk-4.1-0, xdg-utils
Description: Send files between devices on your local network
EOF
chmod 644 "$ROOT/DEBIAN/control" "$ROOT/usr/share/applications/peerdrop.desktop"
chmod 755 "$ROOT"

mkdir -p "$OUT"
dpkg-deb --root-owner-group --build "$ROOT" "$WORK/peerdrop.deb"
mv -f "$WORK/peerdrop.deb" "$DEB"
chmod 644 "$DEB"
(cd "$OUT" && sha256sum "$(basename "$DEB")")
echo "Created $DEB"
echo "Install it with: sudo apt install ./$DEB"
