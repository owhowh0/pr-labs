package grpcbroker

import (
	"bytes"
	"context"
	"fmt"
	"messagebroker/core"
	"messagebroker/grpc/pb"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func newTestGRPCBroker(t *testing.T, dataDir string, auth *core.Authenticator) (*core.Broker, pb.BrokerClient, *syncBuffer, func()) {
	t.Helper()
	store, err := core.NewStore(dataDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	logBuf := &syncBuffer{}
	b := core.NewBroker(store, auth, logBuf)
	srv := NewServer(b)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Close()
		t.Fatalf("net.Listen: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		b.Close()
		_ = srv.Shutdown(context.Background())
		t.Fatalf("grpc.NewClient: %v", err)
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = conn.Close()
			b.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
			<-errCh
		})
	}
	t.Cleanup(cleanup)

	return b, pb.NewBrokerClient(conn), logBuf, cleanup
}

func publishGRPC(t *testing.T, client pb.BrokerClient, topic, sender, body, token string) (*pb.PublishReply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	return client.Publish(ctx, &pb.PublishRequest{
		Topic:  topic,
		Sender: sender,
		Body:   body,
	})
}

func openGRPCStream(t *testing.T, client pb.BrokerClient, topic string) (pb.Broker_SubscribeClient, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.Subscribe(ctx, &pb.SubscribeRequest{Topic: topic})
	if err != nil {
		cancel()
		t.Fatalf("Subscribe %q: %v", topic, err)
	}
	if _, err := stream.Header(); err != nil {
		cancel()
		t.Fatalf("stream.Header %q: %v", topic, err)
	}
	return stream, cancel
}

func recvWithTimeout(t *testing.T, stream pb.Broker_SubscribeClient, timeout time.Duration) *pb.Message {
	t.Helper()
	ch := make(chan *pb.Message, 1)
	errCh := make(chan error, 1)
	go func() {
		msg, err := stream.Recv()
		if err != nil {
			errCh <- err
			return
		}
		ch <- msg
	}()

	select {
	case msg := <-ch:
		return msg
	case err := <-errCh:
		t.Fatalf("stream.Recv error: %v", err)
		return nil
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for gRPC message after %v", timeout)
		return nil
	}
}

func TestPublishSubscribeAndListTopics(t *testing.T) {
	_, client, _, _ := newTestGRPCBroker(t, t.TempDir(), nil)

	streamGrades, cancelGrades := openGRPCStream(t, client, "grades")
	defer cancelGrades()

	streamNews, cancelNews := openGRPCStream(t, client, "news")
	defer cancelNews()

	r1, err := publishGRPC(t, client, "grades", "teacher", "Lab 3 grades are online", "")
	if err != nil {
		t.Fatalf("publish grades #1: %v", err)
	}
	if r1.GetId() != 1 || r1.GetMessage().GetTopic() != "grades" || r1.GetMessage().GetTime() == nil {
		t.Fatalf("unexpected reply #1: %+v", r1)
	}

	r2, err := publishGRPC(t, client, "news", "Ana", "Exam on Friday", "")
	if err != nil {
		t.Fatalf("publish news #1: %v", err)
	}
	if r2.GetId() != 1 {
		t.Fatalf("news id = %d, want 1", r2.GetId())
	}

	r3, err := publishGRPC(t, client, "grades", "teacher", "Updated grades", "")
	if err != nil {
		t.Fatalf("publish grades #2: %v", err)
	}
	if r3.GetId() != 2 {
		t.Fatalf("grades second id = %d, want 2", r3.GetId())
	}

	g1 := recvWithTimeout(t, streamGrades, 2*time.Second)
	g2 := recvWithTimeout(t, streamGrades, 2*time.Second)
	n1 := recvWithTimeout(t, streamNews, 2*time.Second)

	if g1.GetId() != 1 || g2.GetId() != 2 || g1.GetTopic() != "grades" || g2.GetTopic() != "grades" {
		t.Fatalf("unexpected grades stream: %+v, %+v", g1, g2)
	}
	if n1.GetId() != 1 || n1.GetTopic() != "news" || n1.GetBody() != "Exam on Friday" {
		t.Fatalf("unexpected news stream: %+v", n1)
	}

	listReply, err := client.ListTopics(context.Background(), &pb.ListTopicsRequest{})
	if err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	topics := listReply.GetTopics()
	if len(topics) != 2 ||
		topics[0].GetTopic() != "grades" || topics[0].GetSize() != 2 ||
		topics[1].GetTopic() != "news" || topics[1].GetSize() != 1 {
		t.Fatalf("unexpected ListTopics: %+v", topics)
	}
}

func TestConcurrentPublishersAndMultipleSubscribers(t *testing.T) {
	_, client, _, _ := newTestGRPCBroker(t, t.TempDir(), nil)

	const numPubs = 2
	const msgsPerPub = 50
	const totalMsgs = numPubs * msgsPerPub

	streamA, cancelA := openGRPCStream(t, client, "grades")
	defer cancelA()

	streamB, cancelB := openGRPCStream(t, client, "grades")
	defer cancelB()

	var pubWG sync.WaitGroup
	idsMu := sync.Mutex{}
	seenIDs := make(map[int64]bool, totalMsgs)

	for p := 0; p < numPubs; p++ {
		pubWG.Add(1)
		go func(pubIdx int) {
			defer pubWG.Done()
			for i := 0; i < msgsPerPub; i++ {
				reply, err := publishGRPC(t, client, "grades", fmt.Sprintf("pub-%d", pubIdx), fmt.Sprintf("msg-%d-%d", pubIdx, i), "")
				if err != nil {
					t.Errorf("publish: %v", err)
					return
				}
				idsMu.Lock()
				if seenIDs[reply.GetId()] {
					t.Errorf("duplicate ID %d", reply.GetId())
				}
				seenIDs[reply.GetId()] = true
				idsMu.Unlock()
			}
		}(p)
	}
	pubWG.Wait()

	if len(seenIDs) != totalMsgs {
		t.Fatalf("seenIDs = %d, want %d", len(seenIDs), totalMsgs)
	}

	for name, stream := range map[string]pb.Broker_SubscribeClient{"subA": streamA, "subB": streamB} {
		for expectedID := int64(1); expectedID <= totalMsgs; expectedID++ {
			msg := recvWithTimeout(t, stream, 5*time.Second)
			if msg.GetId() != expectedID {
				t.Fatalf("%s received ID %d, want %d (strict order)", name, msg.GetId(), expectedID)
			}
		}
	}
}

func TestDisconnectedAndSlowSubscriberIsolated(t *testing.T) {
	b, client, _, _ := newTestGRPCBroker(t, t.TempDir(), nil)

	_, cancelDead := openGRPCStream(t, client, "grades")
	cancelDead()

	streamAlive, cancelAlive := openGRPCStream(t, client, "grades")
	defer cancelAlive()

	slowSub, err := b.Subscribe("grades", "slow-client:1234")
	if err != nil {
		t.Fatalf("Subscribe slow: %v", err)
	}
	_ = slowSub

	total := core.SubscriberBufferSize + 5
	for i := 1; i <= total; i++ {
		if _, err := publishGRPC(t, client, "grades", "teacher", fmt.Sprintf("m-%d", i), ""); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}

	for i := 1; i <= total; i++ {
		msg := recvWithTimeout(t, streamAlive, 3*time.Second)
		if msg.GetId() != int64(i) {
			t.Fatalf("alive subscriber got id %d, want %d", msg.GetId(), i)
		}
	}

	if got := b.SubscriberCount("grades"); got != 1 {
		t.Fatalf("SubscriberCount(grades) = %d, want 1 (slow subscriber evicted)", got)
	}
}

func TestRestartPersistenceAndAtomicRecovery(t *testing.T) {
	dataDir := t.TempDir()

	_, client1, _, cleanup1 := newTestGRPCBroker(t, dataDir, nil)
	if _, err := publishGRPC(t, client1, "grades", "teacher", "first", ""); err != nil {
		t.Fatalf("publish 1: %v", err)
	}
	if _, err := publishGRPC(t, client1, "grades", "teacher", "second", ""); err != nil {
		t.Fatalf("publish 2: %v", err)
	}
	if _, err := publishGRPC(t, client1, "orders", "Ana", "order-1", ""); err != nil {
		t.Fatalf("publish orders: %v", err)
	}
	cleanup1()

	staleTmp := filepath.Join(dataDir, "grades.12345.tmp")
	if err := os.WriteFile(staleTmp, []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("write stale tmp: %v", err)
	}

	_, client2, _, _ := newTestGRPCBroker(t, dataDir, nil)
	listReply, err := client2.ListTopics(context.Background(), &pb.ListTopicsRequest{})
	if err != nil {
		t.Fatalf("ListTopics after restart: %v", err)
	}
	topics := listReply.GetTopics()
	if len(topics) != 2 ||
		topics[0].GetTopic() != "grades" || topics[0].GetSize() != 2 ||
		topics[1].GetTopic() != "orders" || topics[1].GetSize() != 1 {
		t.Fatalf("unexpected ListTopics after restart: %+v", topics)
	}

	r3, err := publishGRPC(t, client2, "grades", "teacher", "third", "")
	if err != nil {
		t.Fatalf("publish after restart: %v", err)
	}
	if r3.GetId() != 3 {
		t.Fatalf("next ID after restart = %d, want 3", r3.GetId())
	}
}

func TestAuthUnauthenticatedAndPermissionDenied(t *testing.T) {
	tokensPath := filepath.Join(t.TempDir(), "tokens.json")
	tokensJSON := `[
		{"token": "t-teacher", "publisher": "teacher", "topics": ["grades"]},
		{"token": "t-admin", "publisher": "admin", "topics": ["*"]}
	]`
	if err := os.WriteFile(tokensPath, []byte(tokensJSON), 0o644); err != nil {
		t.Fatalf("write tokens.json: %v", err)
	}

	auth, err := core.LoadAuthenticator(tokensPath)
	if err != nil {
		t.Fatalf("LoadAuthenticator: %v", err)
	}

	_, client, _, _ := newTestGRPCBroker(t, t.TempDir(), auth)

	// 1. Missing token -> Unauthenticated
	_, err = publishGRPC(t, client, "grades", "teacher", "hi", "")
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing token code = %v, want Unauthenticated", status.Code(err))
	}

	// 2. Wrong scheme -> Unauthenticated
	ctxBasic := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Basic dGVhY2hlcjoxMjM=")
	_, err = client.Publish(ctxBasic, &pb.PublishRequest{Topic: "grades", Sender: "teacher", Body: "hi"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("basic auth code = %v, want Unauthenticated", status.Code(err))
	}

	// 3. Unknown token -> Unauthenticated
	_, err = publishGRPC(t, client, "grades", "teacher", "hi", "wrong-token")
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unknown token code = %v, want Unauthenticated", status.Code(err))
	}

	// 4. Valid token, disallowed topic -> PermissionDenied
	_, err = publishGRPC(t, client, "orders", "teacher", "hi", "t-teacher")
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("disallowed topic code = %v, want PermissionDenied", status.Code(err))
	}

	// 5. Valid token, allowed topic -> OK
	rOK, err := publishGRPC(t, client, "grades", "teacher", "hi", "t-teacher")
	if err != nil || rOK.GetId() != 1 {
		t.Fatalf("allowed topic err=%v reply=%+v", err, rOK)
	}

	// 6. Wildcard token -> OK
	rAdmin, err := publishGRPC(t, client, "orders", "admin", "all clear", "t-admin")
	if err != nil || rAdmin.GetId() != 1 {
		t.Fatalf("wildcard token err=%v reply=%+v", err, rAdmin)
	}

	// 7. ListTopics and Subscribe remain open
	if _, err := client.ListTopics(context.Background(), &pb.ListTopicsRequest{}); err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	_, cancel := openGRPCStream(t, client, "grades")
	cancel()
}

func TestInvalidRequestsNeverCrash(t *testing.T) {
	_, client, _, _ := newTestGRPCBroker(t, t.TempDir(), nil)

	if _, err := publishGRPC(t, client, "bad$topic", "a", "hi", ""); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid topic code = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := publishGRPC(t, client, "grades", "a", "", ""); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty body code = %v, want InvalidArgument", status.Code(err))
	}

	rOK, err := publishGRPC(t, client, "grades", "teacher", "still alive", "")
	if err != nil || rOK.GetId() != 1 {
		t.Fatalf("post-error publish failed: err=%v reply=%+v", err, rOK)
	}
}

func TestLogLinesContainRequiredFields(t *testing.T) {
	_, client, logBuf, _ := newTestGRPCBroker(t, t.TempDir(), nil)

	stream, cancel := openGRPCStream(t, client, "grades")
	defer cancel()

	if _, err := publishGRPC(t, client, "grades", "teacher", "logged msg", ""); err != nil {
		t.Fatalf("publish: %v", err)
	}
	_ = recvWithTimeout(t, stream, 2*time.Second)

	logs := logBuf.String()
	for _, required := range []string{"REQUEST", "DELIVERY", "client=", "topic=grades", "id=1", "result=OK", "result=ok"} {
		if !strings.Contains(logs, required) {
			t.Fatalf("log missing %q:\n%s", required, logs)
		}
	}
}
