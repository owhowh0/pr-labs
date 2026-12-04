# Lab 3: A Local Network Chat (Go + C# P2P UDP)

Serverless peer-to-peer LAN chat written in **Go** (`go/`) and **C# (.NET 10)** (`csharp/`) using UDP sockets directly, sharing the wire specification in [protocol.md](protocol.md).

## Quick Start

### 1. Build & Run Go Client (`go/`)
```bash
cd go
go build -o chat .
# Local same-PC testing (loopback broadcast):
./chat Ana 9000 secret123 127.255.255.255

# LAN / hotspot testing (open UDP port in firewall first, e.g. sudo ufw allow 9000/udp):
./chat Ana 9000 secret123
```

### 2. Build & Run C# Client (`csharp/`)
```bash
cd csharp
dotnet build -c Release
# Local same-PC testing (loopback broadcast):
dotnet run -- Maria 9000 secret123 127.255.255.255

# LAN / hotspot testing:
dotnet run -- Maria 9000 secret123
```

### 3. Commands
- `hello everyone` — Broadcasts to `[general]` (max 500 chars)
- `/msg <name> <text>` — Sends AES-256-GCM encrypted `[private]` message to `<name>` only
- `/users` — Shows online peers and their `ip:port` endpoints
- `/quit` — Broadcasts `leave` and exits cleanly (`Ctrl+C` kills without `leave`, triggering the 15s timeout on peers)

## Tests

```bash
# Go race-checked unit/integration tests
cd go && go vet ./... && go test -race -v ./...

# Cross-language Go + C# integration & fuzzing suite
python3 tests/run_all.py
```
