# Lab 3: P2P UDP LAN Chat Protocol

Transport: Raw IPv4 UDP sockets (`*net.UDPConn` via `net.ListenConfig`)
Payload: UTF-8 JSON (1 message = 1 UDP datagram)

---

## 1. Two Sockets Per Peer

1. **Broadcast socket (`bcastConn`)**: bound to `0.0.0.0:<port>` with `SO_REUSEADDR` + `SO_REUSEPORT` so multiple peers on the same computer all receive broadcasts.
2. **Peer socket (`peerConn`)**: bound to `0.0.0.0:0` (OS ephemeral port) with `SO_BROADCAST`. Every peer sends all packets from `peerConn`, so `ReadFromUDP` tells receivers the sender's unique `ip:port` for unicast replies and `/msg`.

---

## 2. JSON Message Format

```json
{
  "type": "general",
  "id": "9f1c2a0b",
  "from": "Ana",
  "text": "hello everyone",
  "nonce": "...",
  "data": "..."
}
```

| `type` | Sent To | Purpose |
| :--- | :--- | :--- |
| `join` | Broadcast `255.255.255.255:<port>` | Announced on startup to discover peers and check name uniqueness |
| `here` | Unicast (`src`) | Existing peer answers `join` immediately (`< 1s` discovery) |
| `taken` | Unicast (`src`) | Existing peer rejects duplicate username |
| `alive` | Broadcast `255.255.255.255:<port>` | Heartbeat sent every `5s`; peer expires after `15s` of silence |
| `leave` | Broadcast `255.255.255.255:<port>` | Sent only on `/quit` (not on crash / kill) |
| `general` | Broadcast `255.255.255.255:<port>` | Plaintext message in `text` (`1..500` characters) |
| `private` | Unicast (`peer.Addr`) | Encrypted message (`nonce` + `data`, no plaintext `text`) |

---

## 3. Private Message Encryption (Task 4)

- **KDF**: `PBKDF2-HMAC-SHA256(passphrase, salt="lan-chat-lab3", iterations=100000, keyLen=32)`
- **Cipher**: `AES-256-GCM` with a random `12`-byte nonce per message (`nonce` and `data` encoded as standard Base64).

---

## 4. Limits & Logging

- Max message text: `500` Unicode characters.
- Max datagram size: `2048` bytes.
- Invalid JSON, oversized datagrams, or undecryptable packets are dropped without crashing and logged (`SEND`, `RECV`, `DROP` with timestamp, `ip:port`, kind, and byte size) to `chat_<name>_<port>.log`.
