//go:generate sh -c "PATH=\"$(go env GOPATH)/bin:$PATH\" protoc -I ../proto --go_out=pb --go_opt=paths=source_relative --go-grpc_out=pb --go-grpc_opt=paths=source_relative ../proto/broker.proto"

package grpcbroker

import (
	"context"
	"errors"
	"fmt"
	"messagebroker/core"
	"messagebroker/grpc/pb"
	"net"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Server adapts *core.Broker to gRPC over HTTP/2, implementing core.Transport
// and pb.BrokerServer without any HTTP API.
type Server struct {
	pb.UnimplementedBrokerServer
	*core.Broker
	grpcServer *grpc.Server
}

// NewServer constructs a gRPC transport wrapping the shared core.Broker.
func NewServer(b *core.Broker) *Server {
	s := &Server{Broker: b}
	s.grpcServer = grpc.NewServer(
		grpc.ChainUnaryInterceptor(s.unaryRecoveryInterceptor),
		grpc.ChainStreamInterceptor(s.streamRecoveryInterceptor),
	)
	pb.RegisterBrokerServer(s.grpcServer, s)
	return s
}

// Serve accepts gRPC connections on ln until shutdown or error.
func (s *Server) Serve(ln net.Listener) error {
	return s.grpcServer.Serve(ln)
}

// Shutdown gracefully stops the gRPC server, falling back to Stop on context timeout.
func (s *Server) Shutdown(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.grpcServer.GracefulStop()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.grpcServer.Stop()
		return ctx.Err()
	}
}

// Publish authorizes, validates, persists, and queues a message.
func (s *Server) Publish(ctx context.Context, req *pb.PublishRequest) (*pb.PublishReply, error) {
	client := grpcClientAddr(ctx)
	topic := req.GetTopic()
	authHeader := grpcAuthHeader(ctx)

	msg, err := s.Broker.Publish(authHeader, topic, req.GetSender(), req.GetBody())
	if err != nil {
		grpcErr := mapError(err)
		s.LogRequest(client, topic, "-", status.Code(grpcErr).String()+" ("+err.Error()+")")
		return nil, grpcErr
	}

	s.LogRequest(client, topic, strconv.FormatInt(msg.ID, 10), "OK")
	return &pb.PublishReply{
		Id:      msg.ID,
		Message: toProtoMessage(msg),
	}, nil
}

// Subscribe opens a server-streaming RPC that delivers new messages on the topic.
func (s *Server) Subscribe(req *pb.SubscribeRequest, stream pb.Broker_SubscribeServer) error {
	ctx := stream.Context()
	client := grpcClientAddr(ctx)
	topic := req.GetTopic()

	sub, err := s.Broker.Subscribe(topic, client)
	if err != nil {
		grpcErr := mapError(err)
		s.LogRequest(client, topic, "-", status.Code(grpcErr).String()+" ("+err.Error()+")")
		return grpcErr
	}
	defer s.Broker.Unsubscribe(sub)

	if err := stream.SendHeader(metadata.MD{}); err != nil {
		s.LogRequest(client, topic, "-", "failed to send stream header")
		return err
	}

	s.LogRequest(client, topic, "-", "OK (stream opened)")

	for {
		select {
		case <-ctx.Done():
			s.LogRequest(client, topic, "-", "stream closed by client")
			return nil

		case msg, open := <-sub.Messages():
			if !open {
				return nil
			}
			if err := stream.Send(toProtoMessage(msg)); err != nil {
				s.LogDelivery(sub.Client(), msg.Topic, msg.ID, "failed: "+err.Error())
				return err
			}
			s.LogDelivery(sub.Client(), msg.Topic, msg.ID, "ok")
		}
	}
}

// ListTopics returns all non-empty topics and their message counts.
func (s *Server) ListTopics(ctx context.Context, _ *pb.ListTopicsRequest) (*pb.ListTopicsReply, error) {
	client := grpcClientAddr(ctx)
	topics := s.Broker.ListTopics()

	out := make([]*pb.TopicInfo, len(topics))
	for i, t := range topics {
		out[i] = &pb.TopicInfo{
			Topic: t.Topic,
			Size:  int64(t.Size),
		}
	}

	s.LogRequest(client, "-", "-", "OK")
	return &pb.ListTopicsReply{Topics: out}, nil
}

func (s *Server) unaryRecoveryInterceptor(
	ctx context.Context,
	req any,
	_ *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (resp any, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			s.LogRequest(grpcClientAddr(ctx), "-", "-", fmt.Sprintf("Internal (panic: %v)", rec))
			err = status.Error(codes.Internal, "internal server error")
		}
	}()
	return handler(ctx, req)
}

func (s *Server) streamRecoveryInterceptor(
	srv any,
	ss grpc.ServerStream,
	_ *grpc.StreamServerInfo,
	handler grpc.StreamHandler,
) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			s.LogRequest(grpcClientAddr(ss.Context()), "-", "-", fmt.Sprintf("Internal (panic: %v)", rec))
			err = status.Error(codes.Internal, "internal server error")
		}
	}()
	return handler(srv, ss)
}

func grpcClientAddr(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		return p.Addr.String()
	}
	return "-"
}

func grpcAuthHeader(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get("authorization")
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func mapError(err error) error {
	switch {
	case errors.Is(err, core.ErrUnauthenticated):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, core.ErrForbidden):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, core.ErrInvalidInput):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, "failed to store message")
	}
}

func toProtoMessage(m core.Message) *pb.Message {
	return &pb.Message{
		Id:     m.ID,
		Topic:  m.Topic,
		Sender: m.Sender,
		Body:   m.Body,
		Time:   timestamppb.New(m.Time),
	}
}
