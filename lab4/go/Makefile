.PHONY: all proto build test

all: proto build test

proto:
	go generate ./grpc

build:
	go build -o bin/http-broker ./http/cmd/broker
	go build -o bin/http-publisher ./http/cmd/publisher
	go build -o bin/http-subscriber ./http/cmd/subscriber
	go build -o bin/grpc-broker ./grpc/cmd/broker
	go build -o bin/grpc-publisher ./grpc/cmd/publisher
	go build -o bin/grpc-subscriber ./grpc/cmd/subscriber

test:
	go vet ./...
	go test -race ./...
