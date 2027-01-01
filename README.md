# PeerDrop

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26+-green)](https://golang.org)
[![Wails](https://img.shields.io/badge/Wails-v2-blueviolet)](https://wails.io)
[![Latest Release](https://img.shields.io/github/v/release/Maruf-Hasan1789/peerdrop?include_prereleases)](https://github.com/Maruf-Hasan1789/peerdrop/releases)

**PeerDrop** is a fast, peer-to-peer file transfer tool for local networks.
No cloud. No servers. Just direct LAN transfers using **mDNS** for peer discovery.

---

## 📸 Screenshots

Here’s a quick look at PeerDrop in action:

<!-- Show only two thumbnails -->
[![Screenshot 1](./assets/screenshots/1.png)](./assets/screenshots/1.png)
[![Screenshot 2](./assets/screenshots/2.png)](./assets/screenshots/2.png)
[![Screenshot 2](./assets/screenshots/7.png)](./assets/screenshots/7.png)

<!-- Optional: hidden links for the rest -->
[Screenshot 3](./assets/screenshots/3.png)  
[Screenshot 4](./assets/screenshots/4.png)  
[Screenshot 5](./assets/screenshots/5.png)  
[Screenshot 6](./assets/screenshots/6.png)  
[Screenshot 8](./assets/screenshots/8.png)  
[Screenshot 9](./assets/screenshots/9.png)

## 🚀 Why PeerDrop?

* Transfer files directly over LAN
* Avoid USB drives and cloud uploads
* Share builds, logs, and test artifacts instantly

Designed for **everyone** who needs fast, easy LAN file transfers.

---

## ✨ Features

* ⚡ Fast file transfer over local network (No Http)
* 🌐 Automatic peer discovery using **mDNS**
* 🔒 Encrypted transfers (TLS 1.3)
* 🤝 Pairing with a 6-digit code, and trusted devices
* 📁 Send several files and folders at once
* ⏱ Speed and time remaining, with cancel and resume
* 📂 Open received files, or show them in their folder
* 💾 A warning before accepting more than fits on the disk
* 🔔 System notifications for requests and finished transfers
* 📴 Works without internet
* 🖥 Runs on macOS and Linux, and can be built for Windows
* 🧩 Minimal and intuitive UI

> **Note:** Anyone on the network can pick any display name. To be sure who you are sending to, **pair** the devices: select one, choose **Pair**, and compare the 6-digit code on both screens.

---

## 📥 Releases

Download the latest pre-built releases here:
👉 [PeerDrop Releases](https://github.com/Maruf-Hasan1789/peerdrop/releases)

On Ubuntu, you can also get PeerDrop from the [Snap Store](https://snapcraft.io/peerdrop).

---

## 🛠 Tech Stack

| Component                         | Technology                                      |
|-----------------------------------|-------------------------------------------------|
| **Backend Language**              | Go                                              |
| **Desktop / UI Framework**        | Wails v2 (Vanilla JS + CSS)                     |
| **Networking Protocol**           | TLS 1.3 over TCP                                |
| **Metadata Serialization**        | Protocol Buffers (used exclusively for headers) |
| **File Transfer Method**          | Raw byte streaming over TLS                     |
| **Concurrency Model**             | Goroutines and channels                         |
| **Peer Discovery**                | mDNS on local network                           |
| **Build & Dependency Management** | Go modules + Wails build system                 |

> **Architectural Note:**
> PeerDrop uses a **hybrid transfer design**:
>
> * **Protobuf** handles metadata, handshake, and control messages for structured communication.
> * **Raw bytes** are used for transferring file chunks efficiently, reducing serialization overhead for large files.


## 🛠 Installation

### Ubuntu / Linux

Choose one of the two, as each keeps its own settings and paired devices. Then open **PeerDrop** from your applications.

**From the Snap Store** (recommended, updates by itself):

```bash
sudo snap install peerdrop
```

To send files from USB sticks and other drives, allow access to them:

```bash
sudo snap connect peerdrop:removable-media
```

**As a `.deb`**, for Ubuntu 22.04 or later: download it from the [Releases page](https://github.com/Maruf-Hasan1789/peerdrop/releases), and install it from the folder you downloaded it to:

```bash
sudo apt install ./PeerDrop-*-linux-*.deb
```

Both are for 64-bit Intel and AMD computers.

If a firewall is on, allow connections from your local network, or other devices can't find you or send you files. With `ufw`, and a network such as 192.168.1.x:

```bash
sudo ufw allow from 192.168.1.0/24
```

---

### Windows

There is no Windows download yet. You can [build PeerDrop from source](#build-from-source), but the current version has not been tested on a Windows PC yet.

When Windows asks about the firewall, allow PeerDrop on **private** networks. Your own network has to be set to "Private" in the Windows settings.

Don't use the Windows installers of old beta releases: they can't exchange files with the current version.

---

### macOS Installation

Needs macOS 12 or later, on Intel or Apple Silicon.

1. **Install:** Download the `.dmg` from the [Releases page](https://github.com/Maruf-Hasan1789/peerdrop/releases), open it, and drag **PeerDrop** to your **Applications** folder. If you have an older version, delete **peerdropApp** from there.

2. **Open PeerDrop** from Applications, and confirm that you want to open it.

3. **Allow access** when macOS asks:

* **Local Network:** needed to find other devices and send files
* **Notifications:** tells you about requests and finished transfers while you use another app

If you missed the question about notifications, turn them on in **System Settings → Notifications → PeerDrop**, then restart PeerDrop. Without them, PeerDrop comes to the front when someone wants to send you files.

---

<a id="build-from-source"></a>

## 🏗 Build from Source (Optional)

Each [release](https://github.com/Maruf-Hasan1789/peerdrop/releases) also has its source code as a download.

### Prerequisites

* Go 1.26 or later
* Node.js 18 or later
* Wails v2.17.7, and its folder in your `PATH`:

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.7
export PATH="$PATH:$(go env GOPATH)/bin"
```

On macOS, you also need Apple's command line tools: `xcode-select --install`.

On Ubuntu 22.04 or later, you also need these libraries:

```bash
sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
```

### Get the code

```bash
git clone https://github.com/Maruf-Hasan1789/peerdrop.git
cd peerdrop
```

### Build

On macOS and Windows:

```bash
wails build
```

On Ubuntu:

```bash
wails build -tags webkit2_41
```

The app is then in `build/bin`. To make a `.deb` on Ubuntu instead, run `./package_ubuntu.sh`.

---

## 🧑‍💻 Local Development Setup

If you want to run PeerDrop locally for development or contribute to the project.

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

This will start the backend and frontend in development mode with hot reload. On Ubuntu, use `wails dev -tags webkit2_41`.

---

## 📂 Project Structure

```
peerdrop
├── main.go           # Application entry point
├── internal/         # Core application logic
├── frontend/         # UI (Vanilla JS + CSS used by Wails)
├── build/            # Compiled binaries
├── docs/             # Project documentation
├── wails.json        # Wails configuration
└── go.mod
```

---

## 📚 Documentation

Detailed documentation is available in the **[docs](./docs)** directory.

- **[Architecture](./docs/architecture.md)** – Learn about the internal structure, modules, and data flow.
- **[File Transfer Protocol](./docs/file-transfer-protocol.md)** – How files are offered, sent, verified and confirmed.
- **[Development Guide](./docs/development-guide.md)** – Step-by-step setup, build instructions, and contribution guidelines.
- **[FAQ](./docs/faq.md)** – Common questions and troubleshooting tips.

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

## 🐞 Reporting Bugs

If you encounter a bug, please create an **Issue** and include:

* Operating system
* Steps to reproduce
* Expected behavior
* Logs or screenshots if available

---

## 💡 Feature Requests

Feature suggestions are welcome.
Open an **Issue** describing the idea and use case.

---

## ⭐ Support the Project

If you find **PeerDrop** useful:

* ⭐ Star the repository
* Share it with others
* Report bugs or improvements

Your support helps the project grow 🚀

## Contributors

<a href="https://github.com/Maruf-Hasan1789/peerdrop/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=Maruf-Hasan1789/peerdrop" />
</a>
