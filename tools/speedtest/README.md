# PeerDrop and LocalSend speed test

Sends the same files with both apps between two computers, and compares the times.
It runs by itself once it is started. It works on macOS and Linux.

**[Results](RESULTS.md)**

## Run it

Both computers need Go, this repository, and the same version of the official LocalSend CLI:

```bash
brew install localsend-cli
```

On Linux without Homebrew, download `LocalSend-CLI-…-linux-x86-64.tar.gz` from the
[LocalSend releases](https://github.com/localsend/localsend/releases), unpack it, and
add `-localsend <path to the program>` to both commands below.

Quit the LocalSend app on the receiving computer, as both use port 53317. Then start:

```bash
go run ./tools/speedtest receive
```

And on the sending computer, with the IP address of the other one:

```bash
go run ./tools/speedtest send -to 192.168.0.109
```

It sends one file of 1 GB and a folder with 1,000 files of 4 KB, 5 times with each app.
Change that with `-size` (in MB), `-files` and `-runs`. Every run is saved in `speedtest.csv`.

If a firewall is on, the receiving computer has to allow incoming connections while
this runs. It accepts files from anyone on the network during that time, into a
temporary folder that is removed at the end.

## How it is measured

- **One clock for both apps**, on the receiving computer. It starts when the app creates
  the first file, and stops when the app reports that it has received everything.
  Finding the device, connecting and accepting are not included.
- **"Until on disk"** also waits until Linux has written everything to the disk. It is not
  available if the receiving computer is a Mac.
- **The apps take turns**, and who goes first alternates, so changes of the network affect
  both. The first transfer of each app is not counted.
- **Random data**, which cannot be compressed. Every received file is compared with the original.
- **"Network"** sends the same amount of data without encryption or saving, as a reference.
- **A winner is only named** if its slowest run beat the fastest run of the other app.

## What to know about the result

- Both run without a window. PeerDrop uses the transfer code of the app.
- **LocalSend is its official command line tool, not the app.** The tool sends one file at a
  time, and the app two, so the app is probably faster with many small files.
- Both encrypt, with their default settings. They do not do the same work, though:
  PeerDrop compares every file with its SHA-256 hash and flushes it to the disk before it
  reports the end. The LocalSend CLI does neither, so "Until on disk" is the fairer number.
- The LocalSend CLI saves the files of a folder without the folder, while PeerDrop
  recreates it. The test compares names and contents, not folders.
- This test was written by the developer of PeerDrop. If you publish results, say so, and
  include the devices, the network and `speedtest.csv`.
