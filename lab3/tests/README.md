# Lab 3: Cross-Language Integration & Fuzzing Suite

Automated verification suite testing interoperability between the **Go** (`go/`) and **C#** (`csharp/`) P2P UDP LAN chat clients over `127.255.255.255`.

## Tests Covered

1. **Crypto Interop Vector**: Confirms `PBKDF2-HMAC-SHA256` (`salt="lan-chat-lab3"`, `100,000` rounds) + `AES-256-GCM` matches across Go and C#.
2. **4-Peer Discovery & General Chat**: Spawns 2 Go peers + 2 C# peers sharing one port; verifies `< 1s` discovery, bidirectional general broadcasts, single self-echo, and cross-language duplicate-name rejection.
3. **Encrypted Private Chat & Wrong-Key Drop**: Tests Go $\leftrightarrow$ C# encrypted `/msg` (including 500 4-byte Unicode emojis), unicast isolation (bystander receives 0 private datagrams), and wrong-passphrase `DROP` logging.
4. **Protocol Fuzzing & Clean `/quit`**: Sends 50 malformed/oversized/unknown UDP payloads + broadcast `private` packet to Go and C# sockets, verifies zero crashes + exact `DROP` logging + immediate `/quit` departure detection.

## Run

```bash
python3 run_all.py
```
