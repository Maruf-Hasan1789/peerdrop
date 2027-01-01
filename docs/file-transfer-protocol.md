# PeerDrop Transfer Protocol (PTP)

PeerDrop transfers files with its own protocol over TLS 1.3: Protobuf headers for
metadata, and raw bytes for file contents. This describes **version 3**.

Devices only exchange files if they speak the same version. The schema is in
[`transfer.proto`](../internal/transport/pb/transfer.proto).

| Version | Changes |
|---|---|
| 1 | First version. A hash per chunk; the sender did not learn whether files were saved. |
| 2 | One hash per file. The receiver reports the result of every item. Empty files and folders are sent. |
| 3 | Connections are encrypted, and device IDs are proven. The ID is no longer in the hello. |

---

## 1. Encryption and identity

Each device has a permanent Ed25519 key, created on the first start and kept in
`device_key.pem` in the config folder. Its **ID** is the first 16 bytes of the
SHA-256 of the public key, in hex. Devices announce their ID on the network.

Every connection uses TLS 1.3, and both sides show a self-signed certificate with
their key. No authority is involved. Instead, each side derives the ID from the key
that the other has just proven to own. The connecting side closes the connection if
that is not the ID it meant to reach.

This keeps others on the network from reading or changing a transfer, and from
using the ID of another device. **It does not say who a device belongs to:** anyone
can announce a device with any display name. Pairing answers that.

### Pairing

Two people can check that their devices are talking to each other. Pairing has its
own connection, chosen with ALPN: `peerdrop-pairing` instead of `peerdrop`. After the
hello, only `Pairing` messages follow:

```
A (connects)                                        B
commitment = hash(both IDs, A's nonce) ─────────►
      ◄─────────────────────────────────────────── B's nonce
A's nonce ───────────────────────────────────────►  checks the commitment
           both show code(both IDs, both nonces)
CONFIRMED ───────────────────────────────────────►
      ◄─────────────────────────────────────────── CONFIRMED
```

The users compare the 6-digit codes. Someone in between has to use their own key with
each device, which gives two different codes. Because A is bound to its nonce before
it sees B's, neither side can search for a nonce or key that gives a certain code. An
attacker is left with a chance of one in a million per attempt.

Each device then remembers the ID of the other in `trusted_devices.json`. Either user
can cancel (`REJECTED`), and a device that is already pairing answers `BUSY`. Trust is
kept separately on both devices: removing it on one does not tell the other.

Versions before 3 are not encrypted. Their first byte is always 0, while TLS starts
with 22. They get an unencrypted hello, so that they learn about the version, and
are then disconnected.

---

## 2. Framing

Every message uses the same frame. Numbers are big-endian.

```
┌───────────┬───────────┬─────────────────┬─────────────┐
│ totalLen  │ headerLen │ Protobuf header │ Raw payload │
│ (4 bytes) │ (4 bytes) │ (headerLen)     │ (the rest)  │
└───────────┴───────────┴─────────────────┴─────────────┘
```

`totalLen` counts everything after itself: 4 + the header + the payload. Only
file chunks have a payload.

A peer that breaks these limits is disconnected:

| Limit | Value |
|---|---|
| A whole frame | 32 MB |
| A header | 16 MB, enough for a folder with about 100,000 files |
| A frame before the hello is complete | 64 KB |

---

## 3. Messages

| Message | Direction | Meaning |
|---|---|---|
| `Hello` | Both | My display name, and which version I speak |
| `Handshake` | Sender → receiver | The files on offer |
| `Control` | Receiver → sender | Which of them the user accepts |
| `Chunk` | Sender → receiver | Part of a file, with its bytes as payload |
| `FileDone` | Sender → receiver | The end of a file, with its SHA-256 |
| `RootResult` | Both | How an item ended |

A **root** is one item the user picked: a single file, or a folder with
everything in it. Folders are implied by the paths of their files; those with
nothing in them are listed in `empty_folders`. Links to files are sent as those
files, and links to folders are left out.

---

## 4. A transfer

```
Sender                                              Receiver
Hello ───────────────────────────────────────────►
      ◄─────────────────────────────────────────── Hello
Handshake { roots, total_size, chunk_size } ─────►
                                                   the user decides
      ◄──────────────────── Control { mode, files, resume }
Chunk { root, file, offset } + bytes ────────────►  written to a temporary file
Chunk { root, file, offset } + bytes ────────────►
FileDone { root, file, sha256 } ─────────────────►  flushed and verified
   ... the other files of the root ...
                                                   gets its real name
      ◄──────────────────────── RootResult { root, SAVED }
```

### Hello

The connecting side speaks first. Both always send their hello, so that each
learns the other's version. If the versions differ, both close the connection.

### Handshake and Control

The receiver checks the whole offer before showing it: sizes must add up, names
and paths must be safe, and neither the transfer ID nor a root ID may have been
used before on this connection. The request also shows if the items do not fit on
the disk; then the user is asked even if files are normally accepted without asking.
The answer accepts all roots, some, or none.

A receiver declines after 2 minutes without an answer. A sender gives up a
little later.

### Chunk and FileDone

The chunks of a file arrive in order and without gaps, so `offset` must be where
the last one ended. An empty file has no chunks, only a `FileDone`. A folder
without files is finished by one `FileDone` without a `file_id`.

Several roots can be sent at the same time, with their chunks interleaved.

### RootResult

The receiver sends exactly one for every accepted root. **Only `SAVED` means the
item was delivered:** every file matched its hash, was flushed to disk, and the
item has its real name.

The sender only sends one to say that it will not finish a root.

| Status | Meaning |
|---|---|
| `SAVED` | Verified and saved |
| `DISK_FULL` | No space left on the receiving device |
| `DAMAGED` | A file did not match its hash |
| `UNREADABLE` | The sender cannot read a file, or it became shorter |
| `CANCELLED` | The user of the device that sends this cancelled it |
| `FAILED` | Anything else |

After a failure the receiver removes what it has of that root. The other roots
and the connection carry on. Chunks that were already on their way are ignored.

### Resuming

There is no separate message for this: the sender offers the item again, on a new
connection. If the receiver still has part of it, `resume` in its answer lists, per
file:

| Field | Meaning |
|---|---|
| `offset` | Continue here |
| `complete` | The file is already verified: skip it, with its `FileDone` |

Files that are not listed start from the beginning. The hash in `FileDone` still
covers the whole file, so the sender also reads the part it does not send.

The receiver only continues an item from the same device with the same names, sizes
and modification times.

---

## 5. On the receiving device

An item is received as `<name>.peerdrop-part` in the download folder, and renamed
when it is complete. If the name is taken, it becomes `<name> (1)` and so on;
nothing is ever replaced. The app then remembers where it is under an ID of its own, so
that a sender cannot decide what "Open" opens. A failed transfer removes only what it created.

If the connection is lost, the item is kept for an hour so that it can be resumed.
It is removed when the app exits.

---

## 6. Errors

| Problem | What happens |
|---|---|
| One item cannot be read, saved or verified | `RootResult` with the reason; the rest continues |
| A message breaks the protocol | The connection is closed |
| The connection is lost | Unfinished items fail on both devices, and can be resumed |

---

## 7. Not yet part of the protocol

- **Resuming after the receiving app was restarted.**
