package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"messagebroker/core"
	"messagebroker/grpc/pb"
	"os"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "Usage: %s <broker_addr> <topic>\n", os.Args[0])
		os.Exit(1)
	}

	target := core.StripScheme(os.Args[1])
	topic := os.Args[2]
	if !core.IsValidTopic(topic) {
		fmt.Fprintf(os.Stderr, "Invalid topic %q (use letters, digits, _, -)\n", topic)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect error: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	client := pb.NewBrokerClient(conn)
	stream, err := client.Subscribe(ctx, &pb.SubscribeRequest{Topic: topic})
	if err != nil {
		st, _ := status.FromError(err)
		fmt.Fprintf(os.Stderr, "subscribe failed (%s): %s\n", st.Code(), st.Message())
		os.Exit(1)
	}

	if _, err := stream.Header(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		st, _ := status.FromError(err)
		fmt.Fprintf(os.Stderr, "subscribe failed (%s): %s\n", st.Code(), st.Message())
		os.Exit(1)
	}

	fmt.Fprintf(os.Stderr, "subscribed to [%s] on %s\n", topic, target)

	for {
		msg, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) || status.Code(err) == codes.Canceled || errors.Is(ctx.Err(), context.Canceled) {
				return
			}
			st, _ := status.FromError(err)
			fmt.Fprintf(os.Stderr, "stream closed (%s): %s\n", st.Code(), st.Message())
			os.Exit(1)
		}
		fmt.Printf("[%s] %s: %s\n", msg.GetTopic(), msg.GetSender(), msg.GetBody())
	}
}
