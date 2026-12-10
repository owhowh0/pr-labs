package main

import (
	"bufio"
	"context"
	"fmt"
	"messagebroker/core"
	"messagebroker/grpc/pb"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func main() {
	if len(os.Args) < 4 || len(os.Args) > 5 {
		fmt.Fprintf(os.Stderr, "Usage: %s <broker_addr> <topic> <sender> [token]\n", os.Args[0])
		os.Exit(1)
	}

	target := core.StripScheme(os.Args[1])
	topic := os.Args[2]
	sender := os.Args[3]
	if !core.IsValidTopic(topic) {
		fmt.Fprintf(os.Stderr, "Invalid topic %q (use letters, digits, _, -)\n", topic)
		os.Exit(1)
	}

	token := ""
	if len(os.Args) == 5 {
		token = os.Args[4]
	} else {
		token = os.Getenv("BROKER_TOKEN")
	}

	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect error: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	client := pb.NewBrokerClient(conn)

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 64*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
		}

		reply, err := client.Publish(ctx, &pb.PublishRequest{
			Topic:  topic,
			Sender: sender,
			Body:   line,
		})
		cancel()

		if err != nil {
			st, _ := status.FromError(err)
			fmt.Fprintf(os.Stderr, "publish failed (%s): %s\n", st.Code(), st.Message())
			continue
		}

		fmt.Printf("sent #%d [%s]\n", reply.GetId(), topic)
	}

	if err := scanner.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "stdin error: %v\n", err)
		os.Exit(1)
	}
}
