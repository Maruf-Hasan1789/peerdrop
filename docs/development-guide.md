
## 🧑‍💻 Local Development Setup

If you want to run PeerDrop locally for development or contribute to the project.

### Prerequisites
Make sure you have installed:
- Go 1.26+
- Node.js 18+
- npm 9+
- Git

### Install Wails (if not installed)

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.7
```

Verify installation:

```bash
wails doctor
```

### Run in development mode

```bash
git clone https://github.com/Maruf-Hasan1789/peerdrop.git
cd peerdrop
cd frontend
npm install
cd ..
wails dev
```

On Ubuntu, use `wails dev -tags webkit2_41`.

This will start the backend and frontend in development mode with hot reload.

Set `PEERDROP_LOG=debug` for more detailed logs:

```bash
PEERDROP_LOG=debug wails dev
```

### Checks run by CI

```bash
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go test -race ./...
cd frontend && npm run lint && npm test
```

### Fuzzing

Code that reads data from other devices has fuzz tests. `go test` runs their
examples; run one at a time to search for new failures:

```bash
go test ./internal/transport/tcp -run '^$' -fuzz FuzzReceive -fuzztime 1m
go test ./internal/session -run '^$' -fuzz FuzzSanitizeNames -fuzztime 1m
go test ./internal/session -run '^$' -fuzz FuzzMessages -fuzztime 1m
```

### Benchmarks

```bash
go test ./internal/session -run '^$' -bench Transfer -benchtime 3x -count 3
```

This sends a large file and a folder of small files from disk to disk on this
computer, with encryption. It shows how fast PeerDrop itself can go, without the
network. Run it before and after a change that could affect speed, on the same
computer and with other programs closed. It needs about 1 GB of free space.

To compare PeerDrop with LocalSend between two computers, see
[`tools/speedtest`](../tools/speedtest/README.md).

---



# 🤝 Contributing

Contributions are welcome! If you'd like to improve **PeerDrop**, follow these steps.

### 1️⃣ Fork the Repository

Click the **Fork** button on the repository page.

---

### 2️⃣ Clone Your Fork

```bash
git clone https://github.com/YOUR_USERNAME/peerdrop.git
cd peerdrop
```

---

### 3️⃣ Create a Branch

```bash
git checkout -b feature/your-feature-name
```

---

### 4️⃣ Make Changes

Implement your feature, fix, or improvement.

Please ensure:

* The project builds successfully
* Changes are focused and minimal
* No unrelated files are modified

---

### 5️⃣ Commit Changes

```bash
git commit -m "Peerdrop: short description of change"
```

---

### 6️⃣ Push to GitHub

```bash
git push origin feature/your-feature-name
```

---

### 7️⃣ Open a Pull Request

Go to the main repository and open a **Pull Request** describing your changes.

---

## Making a release

1. Set `productVersion` in `wails.json`. The About page, the macOS app and the Windows app take it from there. The packaging scripts read it too.
2. On a Mac, run `./package_mac.sh beta.1` (leave the label out for a final version). It writes one disk image for Intel and Apple Silicon to `build/release`.
3. On Ubuntu, run `./package_ubuntu.sh beta.1` with the same label. It writes a `.deb` to `build/release`.
4. Tag the commit, for example `v0.1.0-beta.1`, and publish a release on GitHub with the packages.

`package_mac.sh` signs the app and has Apple notarize it, so that macOS opens it without a warning. It needs:

- a **Developer ID Application** certificate with its private key in the keychain, from the paid Apple Developer Program
- a login for notarization, saved once with `xcrun notarytool store-credentials peerdrop-notary`

To try the packaging without them, run `UNSIGNED=1 ./package_mac.sh test`. Don't publish that image: users would have to allow the app in System Settings.

`package_ubuntu.sh` needs Go, Node.js, the Wails version from `go.mod` and these libraries:

```bash
sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
```

The package works on the Ubuntu version it was built on and newer ones, so build it on the oldest one to support (22.04 at least). It is only for the processor type it was built on.

When testing notifications on a Mac, run the app from a normal folder such as Applications. macOS refuses them without asking for an app in a temporary folder. It also counts quitting before the question is answered as a "no", which can be changed in System Settings → Notifications.

### Snap Store

`snap/snapcraft.yaml` builds the snap. GitHub does this for every version tag, and when the snap files change. To start a build yourself, open the [Snap workflow](https://github.com/Maruf-Hasan1789/peerdrop/actions/workflows/snap.yml) and choose "Run workflow". The finished `.snap` is on the page of the run, under "Artifacts".

To build it on your own computer, you need Ubuntu:

```bash
sudo snap install snapcraft --classic
sudo snap install lxd && sudo lxd init --auto
sudo usermod -aG lxd "$USER"   # then log out and in again
```

Build it and install the result. `--dangerous` is needed because it does not come from the store:

```bash
snapcraft pack
sudo snap install --dangerous ./peerdrop_*.snap
```

A snap runs in a sandbox. `internal/app/snap.go` and `internal/opener/portal.go` contain what the app does differently there. To see what the sandbox blocks, run this while using the app:

```bash
sudo snap install snappy-debug && sudo snappy-debug
```

Upload it to the beta channel first, and make it public for everyone once it is tested:

```bash
snapcraft login
snapcraft upload --release=beta ./peerdrop_*.snap
snapcraft release peerdrop <revision> stable
```

Upload a new snap together with each GitHub release, as devices with different protocol versions cannot exchange files.

### Mac App Store

The store version runs in Apple's sandbox: it can only use Downloads, and folders and files that the user picks. `internal/app/appstore.go` contains what is different there, and `build/darwin/appstore.entitlements` lists its permissions.

To try it without store certificates:

```bash
TEST=1 ./package_mac_appstore.sh
open build/release/PeerDrop-sandbox-test.app
```

This copy has its own app ID and settings. macOS asks for local network access again.

For the store, you need:

- the app's ID, `io.github.maruf-hasan1789.peerdrop`, and the app itself in App Store Connect
- an "Apple Distribution" and a "Mac Installer Distribution" certificate in the keychain
- a "Mac App Store Connect" provisioning profile for the app

```bash
./package_mac_appstore.sh 1 path/to/profile.provisionprofile
```

The first argument is the build number. Raise it for every upload. Upload the `.pkg` from `build/release` with Apple's Transporter app, and test it with TestFlight.

The store needs an icon of 1024 pixels. `build/appicon.png` is smaller and gets enlarged, so replace it if there is a bigger original.
