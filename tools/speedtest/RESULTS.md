# Speed test results

PeerDrop's transfer code compared with the official **LocalSend command line tool**, on
2 January 2027. [How it is measured](README.md#how-it-is-measured) ·
[Every run](results/2027-01-02-wifi.csv)

**In short:** both used all of the Wi-Fi for a large file, without a clear difference. For
1,000 small files, PeerDrop took 0.83 seconds and the LocalSend command line tool 5.00.

Median of 5 runs each. The range is the fastest and the slowest run.

| | PeerDrop | LocalSend CLI | Network alone |
|---|---|---|---|
| **One file of 1 GB** | 112.6 s (110.7–130.8) | 110.8 s (103.6–142.1) | 120.0 s (109.1–121.5) |
| **1,000 files of 4 KB** | **0.83 s** (0.81–0.93) | 5.00 s (4.73–5.89) | 0.43 s (0.41–0.59) |
| 1,000 files, until on the disk | **0.84 s** | 5.01 s | |

- **Large file: no clear difference.** The runs overlap. The Wi-Fi was the limit, at about
  9 to 10 MB/s, and varied more than the two apps differ. That is also why both could be
  faster than "Network alone".
- **Small files: PeerDrop was 6 times as fast** as the command line tool. That tool sends
  each file in a request of its own and waits for the answer before the next one, which
  costs time on Wi-Fi. PeerDrop sends them in one continuous stream.

## Limits

- **This is not the LocalSend app.** The app uploads two files at the same time instead of
  one, so it is probably faster with small files than the tool measured here.
- One network, one direction, and one pair of computers. On a faster network, the result
  for large files could be different.
- PeerDrop ran without its window.
- PeerDrop checks the SHA-256 hash of every file before it reports the end. The LocalSend
  command line tool does not.
- The test was written by the developer of PeerDrop. You can
  [run it yourself](README.md).

## Setup

| | |
|---|---|
| Sender | MacBook Air (M4), macOS 26.7.3 |
| Receiver | Ubuntu, Linux 6.8.0-52, x86-64 |
| Network | Wi-Fi 802.11n, 2.4 GHz, 20 MHz |
| PeerDrop | commit `285e664` (0.1.0 and later changes) |
| LocalSend | command line tool 1.19.1 |
