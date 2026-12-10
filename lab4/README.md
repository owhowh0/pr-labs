# Lab 4: A Message Broker (Part 1: HTTP & Part 2: gRPC in Go)

Message broker in **Go** (`go/`) split into a protocol-agnostic core (`core/`) and two `core.Transport` implementations:
- `http/` — **Part 1: HTTP/1.1** (`net/http` stdlib only, zero external dependencies)
- `grpc/` — **Part 2: gRPC over HTTP/2** ([proto/broker.proto](go/proto/broker.proto), no HTTP API)

See [protocol.md](protocol.md) for the wire specifications.

## Build All Binaries (`go/bin/`)

```bash
cd go
go build -o bin/http-broker ./http/cmd/broker
go build -o bin/http-publisher ./http/cmd/publisher
go build -o bin/http-subscriber ./http/cmd/subscriber

go build -o bin/grpc-broker ./grpc/cmd/broker
go build -o bin/grpc-publisher ./grpc/cmd/publisher
go build -o bin/grpc-subscriber ./grpc/cmd/subscriber
```

## Part 1: Run HTTP Broker, Publisher, Subscriber

```bash
cd go
./bin/http-broker -addr :8080 -data data -tokens tokens.json -log broker.log
./bin/http-subscriber 127.0.0.1:8080 grades
./bin/http-publisher 127.0.0.1:8080 grades teacher teacher-secret-token
```

## Part 2: Run gRPC Broker, Publisher, Subscriber

```bash
cd go
./bin/grpc-broker -addr :50051 -data data -tokens tokens.json -log broker.log
./bin/grpc-subscriber 127.0.0.1:50051 grades
./bin/grpc-publisher 127.0.0.1:50051 grades teacher teacher-secret-token
```

For two-computer LAN testing, open TCP port `8080` (Part 1) or `50051` (Part 2) on the broker host (`sudo ufw allow 8080/tcp` / `sudo ufw allow 50051/tcp`).

## Regenerate gRPC Code

```bash
cd go
PATH="$(go env GOPATH)/bin:$PATH" protoc -I proto \
  --go_out=grpc/pb --go_opt=paths=source_relative \
  --go-grpc_out=grpc/pb --go-grpc_opt=paths=source_relative \
  proto/broker.proto
```

## Tests

```bash
cd go
go vet ./...
go test -race -v ./...
```
