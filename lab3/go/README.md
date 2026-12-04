# Lab 3: P2P UDP LAN Chat — Go Client

Member 1 implementation for Lab 3 (`Lab 3 - A Local Network Chat`) using Go's `net.ListenConfig` + `*net.UDPConn` directly with zero external dependencies.

## Build & Run

```bash
cd lab3/go
go build -o chat .
./chat <name> <port> <passphrase> [broadcast_ip]
```

### Same-Machine Testing (loopback broadcast, works with `ufw` active)
```bash
./chat Ana 9000 secret123 127.255.255.255
./chat Ion 9000 secret123 127.255.255.255
```

### Multi-Computer LAN / Hotspot
```bash
sudo ufw allow 9000/udp
./chat Ana 9000 secret123
```

## Tests

```bash
go vet ./...
go test -race -v ./...
```
