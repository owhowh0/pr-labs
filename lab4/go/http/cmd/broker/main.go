package main

import (
	"messagebroker/core"
	httpbroker "messagebroker/http"
)

func main() {
	core.RunCLI(":8080", func(b *core.Broker) core.Transport {
		return httpbroker.NewServer(b)
	})
}
