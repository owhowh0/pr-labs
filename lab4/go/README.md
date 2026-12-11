# Lab 4: Go Message Broker (`core` + `http` + `grpc`)

- `core/` — Shared `Broker`, `Store`, `Authenticator`, `Transport` interface, and `RunCLI` (Go stdlib only).
- `http/` — Part 1 HTTP/1.1 transport (`httpbroker.Server` embedding `*core.Broker`, stdlib only) + CLIs.
- `grpc/` — Part 2 gRPC transport (`grpcbroker.Server` embedding `*core.Broker` and `pb.UnimplementedBrokerServer`, no HTTP API) + CLIs.
- `proto/` — Shared `broker.proto` contract.

## Build & Test

```bash
cd lab4/go
make          # proto + build + test
make proto    # or: go generate ./...
make build    # build all 6 binaries in bin/
make test     # go vet ./... && go test -race ./...
```
