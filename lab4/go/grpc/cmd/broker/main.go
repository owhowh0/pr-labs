package main

import (
	"messagebroker/core"
	grpcbroker "messagebroker/grpc"
)

func main() {
	core.RunCLI(":50051", func(b *core.Broker) core.Transport {
		return grpcbroker.NewServer(b)
	})
}
