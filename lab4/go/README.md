# Lab 4: Go Message Broker (`core` + `http` + `grpc`)

- `core/` — Shared `Broker`, `Store`, `Authenticator`, `Transport` interface, and `RunCLI` (Go stdlib only).
- `http/` — Part 1 HTTP/1.1 transport (`httpbroker.Server` embedding `*core.Broker`, stdlib only) + CLIs.
- `grpc/` — Part 2 gRPC transport (`grpcbroker.Server` embedding `*core.Broker` and `pb.UnimplementedBrokerServer`, no HTTP API) + CLIs.
- `proto/` — Shared `broker.proto` contract.

## Build & Test

```bash
cd lab4/go
go vet ./...
go test -race -v ./...

go build -o bin/http-broker ./http/cmd/broker
go build -o bin/http-publisher ./http/cmd/publisher
go build -o bin/http-subscriber ./http/cmd/subscriber

go build -o bin/grpc-broker ./grpc/cmd/broker
go build -o bin/grpc-publisher ./grpc/cmd/publisher
go build -o bin/grpc-subscriber ./grpc/cmd/subscriber
```
