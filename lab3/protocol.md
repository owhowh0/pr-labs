# Lab 3: P2P UDP LAN Chat Protocol

Transport: Raw IPv4 UDP sockets (`*net.UDPConn` via `net.ListenConfig` in Go; `System.Net.Sockets.Socket` with `SocketType.Dgram` in C#)
Payload: UTF-8 JSON (1 message = 1 UDP datagram)

---

## 1. Two Sockets Per Peer

1. **Broadcast socket (`bcastConn` / `_bcastSock`)**: bound to `0.0.0.0:<port>` with `SO_REUSEADDR` + `SO_REUSEPORT` (`SO_REUSEADDR` on Windows) so multiple peers on the same computer all receive broadcasts. Accepts only `join`, `alive`, `leave`, `general`.
2. **Peer socket (`peerConn` / `_peerSock`)**: bound to `0.0.0.0:0` (OS ephemeral port) with `SO_BROADCAST`. Every peer sends all packets from this socket, so `ReadFromUDP` / `ReceiveFrom` tells receivers the sender's unique `ip:port` for unicast replies and `/msg`. Accepts only `here`, `taken`, `private`.

When no `[broadcast_ip]` CLI argument is provided, both clients automatically detect the active LAN interface's directed subnet broadcast address (e.g., `192.168.43.255` on a hotspot without internet), falling back to `255.255.255.255`.

---

## 2. JSON Message Format

```json
{
  "type": "general",
  "id": "9f1c2a0b",
  "from": "Ana",
  "to": "Ion",
  "text": "hello everyone",
  "nonce": "...",
  "data": "..."
}
```

| `type` | Sent To | Purpose |
| :--- | :--- | :--- |
| `join` | Broadcast `<bcast>:<port>` | Announced on startup to discover peers and check name uniqueness |
| `here` | Unicast (`src`) | Existing peer answers `join` immediately (`< 1s` discovery) |
| `taken` | Unicast (`src`) | Existing peer rejects duplicate username |
| `alive` | Broadcast `<bcast>:<port>` | Heartbeat sent every `5s`; peer expires after `15s` of silence |
| `leave` | Broadcast `<bcast>:<port>` | Sent only on `/quit` (not on crash / kill) |
| `general` | Broadcast `<bcast>:<port>` | Plaintext message in `text` (`1..500` characters) |
| `private` | Unicast (`peer.Addr`) | Encrypted message (`to` + `nonce` + `data`, no plaintext `text`) |

---

## 3. Private Message Encryption (Task 4)

- **KDF**: `PBKDF2-HMAC-SHA256(passphrase, salt="lan-chat-lab3", iterations=100000, keyLen=32)`
- **Cipher**: `AES-256-GCM` with a random `12`-byte nonce per message (`nonce` and `data` encoded as standard Base64).

### Verified Cross-Language Test Vector
- **Passphrase**: `"secret123"`
- **Derived 32-byte key (hex)**: `f415b0e5774b79fdef58ba104e916ad339351b2163effdac11cd70cafe21ecf0`
- **Plaintext**: `"see you at five"`
- **Fixed 12-byte nonce (hex)**: `000102030405060708090a0b` (`Base64`: `"AAECAwQFBgcICQoL"`)
- **`data` (Base64 ciphertext || 16B GCM tag)**: `"FydonDPb1psClV5aqGQ1Om1TESLW+jESNQfVNYCSzA=="`

---

## 4. Limits & Logging

- Max message text: `500` Unicode characters.
- Max datagram size: `4096` bytes (receive buffer `65535` bytes so oversized datagrams log exact size).
- Invalid JSON, oversized datagrams, or undecryptable packets are dropped without crashing and logged (`SEND`, `RECV`, `DROP` with timestamp, `ip:port`, kind, and byte size) to `chat_<name>_<port>.log`.
