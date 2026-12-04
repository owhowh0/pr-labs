# Lab 3: P2P UDP LAN Chat — C# Client (.NET 10)

Member 2 implementation for Lab 3 (`Lab 3 - A Local Network Chat`).
Uses raw `System.Net.Sockets.Socket` (`AddressFamily.InterNetwork`, `SocketType.Dgram`, `ProtocolType.Udp`) directly without `UdpClient` or third-party packages, and interoperates with the Go client over [../protocol.md](../protocol.md).

---

## 1. Prerequisites

.NET 10 SDK (`dotnet --version`).

---

## 2. Build & Run (`csharp/`)

```bash
cd lab3/csharp
dotnet build -c Release
dotnet run -- Maria 9000 secret123
```

### Same-Machine Testing (loopback broadcast, works with `ufw` active)
```bash
dotnet run -- Maria 9000 secret123 127.255.255.255
```

### Multi-Computer LAN / Hotspot
```bash
# On Linux with ufw enabled, allow the chat UDP port first:
sudo ufw allow 9000/udp

dotnet run -- Maria 9000 secret123
```

### Commands
- `hello everyone` — Broadcasts to `[general]` (max 500 characters)
- `/msg Ana see you at five` — Encrypts (`PBKDF2-SHA256` + `AES-256-GCM`) and unicasts to `Ana`
- `/users` — Lists online peers and their `ip:port` endpoints
- `/quit` — Broadcasts `leave` and exits cleanly (`Ctrl+C` exits without `leave`, triggering the 15s timeout on peers)

---

## 3. Cross-Language Integration Test Suite

Run the Go + C# interoperability & fuzzing suite from `tests/`:

```bash
python3 ../tests/run_all.py
```
