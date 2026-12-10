# Lab 4: Message Broker Protocol (Part 1: HTTP & Part 2: gRPC)

Both transports share the same core broker ([go/core](go/core)): per-topic sequential IDs (`1, 2, 3, ...`), UTC timestamps, FIFO background delivery queue, atomic disk persistence (`*.json` via temp file + `fsync` + `rename`), and Bearer token ACL (`tokens.json`).

---

## Part 1: HTTP/1.1 REST + Streaming (`go/http`)

Transport: `net/http` (stdlib only). Payload: UTF-8 JSON (`application/json`), streaming over NDJSON (`application/x-ndjson`) or SSE (`text/event-stream`).

| Method & Path | Purpose | Success Status |
| :--- | :--- | :--- |
| `POST /topics/{topic}/messages` | Queue a message for `topic` | `202 Accepted` |
| `GET /topics/{topic}/stream` | Stream new messages for `topic` as they arrive | `200 OK` |
| `GET /topics` | List non-empty topics and their message counts | `200 OK` |

- Missing/invalid `Authorization: Bearer <token>` -> `401 Unauthorized` + `WWW-Authenticate: Bearer`.
- Valid token lacking topic permission -> `403 Forbidden`.
- Invalid topic (`[A-Za-z0-9_-]`, `1..64` chars) or body -> `400 Bad Request`.

---

## Part 2: gRPC over HTTP/2 (`go/grpc`)

Contract: [go/proto/broker.proto](go/proto/broker.proto) (NO HTTP API in Part 2).

```protobuf
service Broker {
  rpc Publish (PublishRequest) returns (PublishReply);
  rpc Subscribe (SubscribeRequest) returns (stream Message);
  rpc ListTopics (ListTopicsRequest) returns (ListTopicsReply);
}
```

- `Publish` reads `authorization: Bearer <token>` from incoming gRPC metadata.
- Missing/invalid token -> `codes.Unauthenticated`.
- Valid token lacking topic permission -> `codes.PermissionDenied`.
- Invalid topic or empty sender/body -> `codes.InvalidArgument`.
- `Subscribe` flushes initial stream metadata immediately and streams `pb.Message` (with `google.protobuf.Timestamp`) as messages arrive.
