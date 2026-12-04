# Lab 3: A Local Network Chat — 50/50 Task Breakdown

## 1. Architecture & Language Split

- **Client 1**: **Go** (Member 1) — Serverless P2P UDP client (`net.ListenConfig` + `*net.UDPConn`), concurrent receiver/heartbeat goroutines, PBKDF2 + AES-256-GCM encryption, unit/integration suite (`go test -race`).
- **Client 2 & Cross-Language Test Harness**: **C# (.NET 10)** (Member 2) — Independent P2P UDP client (`Socket` with `AddressFamily.InterNetwork`, `SocketType.Dgram`, `ProtocolType.Udp`, zero `UdpClient`), multi-threaded receiver & heartbeat loops, automated Go + C# interoperability and fuzzing suite (`tests/run_all.py`).
- **Bonus Achieved**: Satisfies Lab Section 8 bonus (*"two chats written by different students, or in two different programming languages, talking to each other"*).
- **Protocol**: Raw IPv4 UDP sockets, UTF-8 JSON datagrams (`protocol.md`).

---

## 2. Work Breakdown

### Member 1: Go Side (`go/` Client + Protocol Spec)

- [x] Define `protocol.md` (two-socket layout, JSON message schemas, `5s`/`15s` timers, `PBKDF2-SHA256` + `AES-256-GCM` verified test vector).
- [x] **Task 1**: Bind `bcastConn` (`0.0.0.0:<port>`, `SO_REUSEADDR`/`SO_REUSEPORT`) and `peerConn` (`0.0.0.0:0`, `SO_BROADCAST`), broadcast `general` messages (`<= 500` chars), filter self-loopback via `id`, log `SEND`/`RECV`/`DROP`.
- [x] **Task 2**: Broadcast `join`, collect immediate `here` replies (`< 1s` discovery), reject duplicate names (`taken` + `id` tie-breaker), `5s` `alive` heartbeat, `15s` timeout, `/quit`, `/users`.
- [x] **Task 3 & 4**: Unicast `/msg <name> <text>` directly to target peer's ephemeral `peerConn` port, encrypted with `PBKDF2-SHA256` + `AES-256-GCM`.
- [x] Race-tested Go suite (`go/chat_test.go`).

### Member 2: C# Side (`csharp/` Client + `tests/` Harness)

- [x] Open raw UDP `_bcastSock` (`0.0.0.0:<port>`) and `_peerSock` (`0.0.0.0:0`) using `System.Net.Sockets.Socket` (`SocketType.Dgram`, no `UdpClient`).
- [x] Implement `protocol.md` JSON validation, `join`/`here`/`taken`/`alive`/`leave` state machine, and self-loopback `id` filter.
- [x] Implement `/msg`, `/users`, `/quit`, and general text console with background `ReceiveFrom` threads and `lock`-protected peer state.
- [x] Implement `Rfc2898DeriveBytes.Pbkdf2` + `AesGcm` (`Crypto.cs`) matching Go's key derivation and ciphertext layout.
- [x] Cross-language integration & fuzzing suite (`tests/run_all.py`) verifying Go $\leftrightarrow$ C# general chat, duplicate-name rejection, 500-emoji encrypted `/msg`, wrong-key `DROP`, 50 hostile fuzz datagrams, and `/quit`.

---

## 3. Repository Structure

```text
lab3/
├── Lab 3 - A LAN chat.pdf
├── protocol.md                 # Shared wire & crypto specification
├── tasks.md                    # 50/50 task breakdown
├── README.md                   # Build & run instructions
├── go/                         # Member 1 (Go P2P UDP Client)
│   ├── go.mod
│   ├── main.go
│   ├── socket.go
│   ├── socket_windows.go
│   ├── crypto.go
│   ├── peer.go
│   ├── chat_test.go
│   └── README.md
├── csharp/                     # Member 2 (C# .NET 10 P2P UDP Client)
│   ├── LanChat.csproj
│   ├── Program.cs
│   ├── SocketHelper.cs
│   ├── Crypto.cs
│   ├── Peer.cs
│   └── README.md
├── tests/                      # Go + C# Integration Test Suite
│   ├── peer_manager.py
│   ├── run_all.py
│   └── README.md
└── report/                     # LaTeX Academic Report
    ├── labreport.cls
    ├── titlesec.sty
    ├── report.tex
    └── report.pdf
```
