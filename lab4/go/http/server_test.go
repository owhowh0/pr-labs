package httpbroker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"messagebroker/core"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

func newTestBroker(t *testing.T, dataDir string, auth *core.Authenticator) (*core.Broker, *httptest.Server, *syncBuffer) {
	t.Helper()
	store, err := core.NewStore(dataDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	logBuf := &syncBuffer{}
	b := core.NewBroker(store, auth, logBuf)
	s := NewServer(b)
	srv := httptest.NewServer(s)
	t.Cleanup(func() {
		b.Close()
		srv.Close()
	})
	return b, srv, logBuf
}

func publishHTTP(t *testing.T, baseURL, topic, sender, body, token string) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(PublishRequest{Sender: sender, Body: body})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/topics/"+topic+"/messages", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("Do publish: %v", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return resp, respBody
}

func openStream(t *testing.T, baseURL, topic, accept string) (*http.Response, *bufio.Scanner, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/topics/"+topic+"/stream", nil)
	if err != nil {
		cancel()
		t.Fatalf("NewRequest stream: %v", err)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("Do stream: %v", err)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	return resp, scanner, cancel
}

func readNextMessage(t *testing.T, scanner *bufio.Scanner, timeout time.Duration) core.Message {
	t.Helper()
	ch := make(chan core.Message, 1)
	errCh := make(chan error, 1)
	go func() {
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			var msg core.Message
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				errCh <- err
				return
			}
			ch <- msg
			return
		}
		if err := scanner.Err(); err != nil {
			errCh <- err
		} else {
			errCh <- io.EOF
		}
	}()

	select {
	case msg := <-ch:
		return msg
	case err := <-errCh:
		t.Fatalf("stream read error: %v", err)
		return core.Message{}
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for stream message after %v", timeout)
		return core.Message{}
	}
}

func TestPublishDeliverAndListTopics(t *testing.T) {
	_, srv, _ := newTestBroker(t, t.TempDir(), nil)

	respGrades, scanGrades, cancelGrades := openStream(t, srv.URL, "grades", "")
	defer cancelGrades()
	defer respGrades.Body.Close()
	if respGrades.StatusCode != http.StatusOK {
		t.Fatalf("grades stream status = %d, want 200", respGrades.StatusCode)
	}

	respNews, scanNews, cancelNews := openStream(t, srv.URL, "news", "")
	defer cancelNews()
	defer respNews.Body.Close()
	if respNews.StatusCode != http.StatusOK {
		t.Fatalf("news stream status = %d, want 200", respNews.StatusCode)
	}

	r1, b1 := publishHTTP(t, srv.URL, "grades", "teacher", "Lab 3 grades are online", "")
	if r1.StatusCode != http.StatusAccepted {
		t.Fatalf("publish status = %d, want 202 (%s)", r1.StatusCode, string(b1))
	}
	var m1 core.Message
	if err := json.Unmarshal(b1, &m1); err != nil {
		t.Fatalf("unmarshal publish reply: %v", err)
	}
	if m1.ID != 1 || m1.Topic != "grades" || m1.Sender != "teacher" || m1.Body != "Lab 3 grades are online" || m1.Time.IsZero() {
		t.Fatalf("unexpected message: %+v", m1)
	}

	r2, b2 := publishHTTP(t, srv.URL, "news", "Ana", "Exam on Friday", "")
	if r2.StatusCode != http.StatusAccepted {
		t.Fatalf("publish news status = %d, want 202", r2.StatusCode)
	}
	var m2 core.Message
	if err := json.Unmarshal(b2, &m2); err != nil {
		t.Fatalf("unmarshal news reply: %v", err)
	}
	if m2.ID != 1 {
		t.Fatalf("news first id = %d, want 1", m2.ID)
	}

	r3, b3 := publishHTTP(t, srv.URL, "grades", "teacher", "Updated grades", "")
	if r3.StatusCode != http.StatusAccepted {
		t.Fatalf("publish grades #2 status = %d, want 202", r3.StatusCode)
	}
	var m3 core.Message
	if err := json.Unmarshal(b3, &m3); err != nil {
		t.Fatalf("unmarshal grades #2: %v", err)
	}
	if m3.ID != 2 {
		t.Fatalf("grades second id = %d, want 2", m3.ID)
	}

	gotG1 := readNextMessage(t, scanGrades, 2*time.Second)
	gotG2 := readNextMessage(t, scanGrades, 2*time.Second)
	gotN1 := readNextMessage(t, scanNews, 2*time.Second)

	if gotG1.ID != 1 || gotG2.ID != 2 || gotG1.Topic != "grades" || gotG2.Topic != "grades" {
		t.Fatalf("unexpected grades delivery: %+v, %+v", gotG1, gotG2)
	}
	if gotN1.ID != 1 || gotN1.Topic != "news" || gotN1.Body != "Exam on Friday" {
		t.Fatalf("unexpected news delivery: %+v", gotN1)
	}

	topicsResp, err := http.Get(srv.URL + "/topics")
	if err != nil {
		t.Fatalf("GET /topics: %v", err)
	}
	defer topicsResp.Body.Close()
	if topicsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /topics status = %d, want 200", topicsResp.StatusCode)
	}
	var topics []core.TopicInfo
	if err := json.NewDecoder(topicsResp.Body).Decode(&topics); err != nil {
		t.Fatalf("decode /topics: %v", err)
	}
	if len(topics) != 2 || topics[0] != (core.TopicInfo{Topic: "grades", Size: 2}) || topics[1] != (core.TopicInfo{Topic: "news", Size: 1}) {
		t.Fatalf("unexpected /topics: %+v", topics)
	}
}

func TestConcurrentPublishersAndMultipleSubscribers(t *testing.T) {
	_, srv, _ := newTestBroker(t, t.TempDir(), nil)

	const numPubs = 2
	const msgsPerPub = 50
	const totalMsgs = numPubs * msgsPerPub

	respA, scanA, cancelA := openStream(t, srv.URL, "grades", "")
	defer cancelA()
	defer respA.Body.Close()

	respB, scanB, cancelB := openStream(t, srv.URL, "grades", "")
	defer cancelB()
	defer respB.Body.Close()

	var pubWG sync.WaitGroup
	idsMu := sync.Mutex{}
	seenIDs := make(map[int64]bool, totalMsgs)

	for p := 0; p < numPubs; p++ {
		pubWG.Add(1)
		go func(pubIdx int) {
			defer pubWG.Done()
			for i := 0; i < msgsPerPub; i++ {
				resp, raw := publishHTTP(t, srv.URL, "grades", fmt.Sprintf("pub-%d", pubIdx), fmt.Sprintf("msg-%d-%d", pubIdx, i), "")
				if resp.StatusCode != http.StatusAccepted {
					t.Errorf("publish status = %d", resp.StatusCode)
					return
				}
				var m core.Message
				if err := json.Unmarshal(raw, &m); err != nil {
					t.Errorf("unmarshal: %v", err)
					return
				}
				idsMu.Lock()
				if seenIDs[m.ID] {
					t.Errorf("duplicate ID %d", m.ID)
				}
				seenIDs[m.ID] = true
				idsMu.Unlock()
			}
		}(p)
	}
	pubWG.Wait()

	if len(seenIDs) != totalMsgs {
		t.Fatalf("seenIDs = %d, want %d", len(seenIDs), totalMsgs)
	}

	for name, scan := range map[string]*bufio.Scanner{"subA": scanA, "subB": scanB} {
		for expectedID := int64(1); expectedID <= totalMsgs; expectedID++ {
			msg := readNextMessage(t, scan, 5*time.Second)
			if msg.ID != expectedID {
				t.Fatalf("%s received ID %d, want %d (strict order)", name, msg.ID, expectedID)
			}
		}
	}
}

func TestDisconnectedAndSlowSubscriberIsolated(t *testing.T) {
	b, srv, _ := newTestBroker(t, t.TempDir(), nil)

	respDead, _, cancelDead := openStream(t, srv.URL, "grades", "")
	cancelDead()
	_ = respDead.Body.Close()

	respAlive, scanAlive, cancelAlive := openStream(t, srv.URL, "grades", "")
	defer cancelAlive()
	defer respAlive.Body.Close()

	slowSub, err := b.Subscribe("grades", "slow-client:1234")
	if err != nil {
		t.Fatalf("Subscribe slow: %v", err)
	}
	_ = slowSub

	total := core.SubscriberBufferSize + 5
	for i := 1; i <= total; i++ {
		resp, _ := publishHTTP(t, srv.URL, "grades", "teacher", fmt.Sprintf("m-%d", i), "")
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("publish %d status = %d", i, resp.StatusCode)
		}
	}

	for i := 1; i <= total; i++ {
		msg := readNextMessage(t, scanAlive, 3*time.Second)
		if msg.ID != int64(i) {
			t.Fatalf("alive subscriber got id %d, want %d", msg.ID, i)
		}
	}

	if got := b.SubscriberCount("grades"); got != 1 {
		t.Fatalf("SubscriberCount(grades) = %d, want 1 (slow subscriber evicted)", got)
	}
}

func TestSSEStreamingNegotiation(t *testing.T) {
	_, srv, _ := newTestBroker(t, t.TempDir(), nil)

	resp, scan, cancel := openStream(t, srv.URL, "news", "text/event-stream")
	defer cancel()
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	publishHTTP(t, srv.URL, "news", "Ana", "SSE works", "")
	msg := readNextMessage(t, scan, 2*time.Second)
	if msg.Body != "SSE works" || msg.ID != 1 {
		t.Fatalf("unexpected SSE message: %+v", msg)
	}
}

func TestRestartPersistenceAndAtomicRecovery(t *testing.T) {
	dataDir := t.TempDir()

	store1, err := core.NewStore(dataDir)
	if err != nil {
		t.Fatalf("NewStore 1: %v", err)
	}
	b1 := core.NewBroker(store1, nil, io.Discard)
	srv1 := httptest.NewServer(NewServer(b1))

	publishHTTP(t, srv1.URL, "grades", "teacher", "first", "")
	publishHTTP(t, srv1.URL, "grades", "teacher", "second", "")
	publishHTTP(t, srv1.URL, "orders", "Ana", "order-1", "")

	b1.Close()
	srv1.Close()

	staleTmp := filepath.Join(dataDir, "grades.12345.tmp")
	if err := os.WriteFile(staleTmp, []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("write stale tmp: %v", err)
	}

	_, srv2, _ := newTestBroker(t, dataDir, nil)

	topicsResp, err := http.Get(srv2.URL + "/topics")
	if err != nil {
		t.Fatalf("GET /topics after restart: %v", err)
	}
	defer topicsResp.Body.Close()
	var topics []core.TopicInfo
	if err := json.NewDecoder(topicsResp.Body).Decode(&topics); err != nil {
		t.Fatalf("decode /topics: %v", err)
	}
	if len(topics) != 2 || topics[0] != (core.TopicInfo{Topic: "grades", Size: 2}) || topics[1] != (core.TopicInfo{Topic: "orders", Size: 1}) {
		t.Fatalf("unexpected /topics after restart: %+v", topics)
	}

	r3, b3 := publishHTTP(t, srv2.URL, "grades", "teacher", "third", "")
	if r3.StatusCode != http.StatusAccepted {
		t.Fatalf("publish after restart status = %d", r3.StatusCode)
	}
	var m3 core.Message
	if err := json.Unmarshal(b3, &m3); err != nil {
		t.Fatalf("unmarshal m3: %v", err)
	}
	if m3.ID != 3 {
		t.Fatalf("next ID after restart = %d, want 3", m3.ID)
	}
}

func TestAuthUnauthorizedAndForbidden(t *testing.T) {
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

	_, srv, _ := newTestBroker(t, t.TempDir(), auth)

	rNoTok, _ := publishHTTP(t, srv.URL, "grades", "teacher", "hi", "")
	if rNoTok.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", rNoTok.StatusCode)
	}
	if got := rNoTok.Header.Get("WWW-Authenticate"); got != "Bearer" {
		t.Fatalf("WWW-Authenticate = %q, want Bearer", got)
	}

	reqBasic, _ := http.NewRequest(http.MethodPost, srv.URL+"/topics/grades/messages", strings.NewReader(`{"sender":"teacher","body":"hi"}`))
	reqBasic.Header.Set("Authorization", "Basic dGVhY2hlcjoxMjM=")
	rBasic, err := (&http.Client{Timeout: 5 * time.Second}).Do(reqBasic)
	if err != nil {
		t.Fatalf("Do basic: %v", err)
	}
	_ = rBasic.Body.Close()
	if rBasic.StatusCode != http.StatusUnauthorized {
		t.Fatalf("basic auth status = %d, want 401", rBasic.StatusCode)
	}

	rUnknown, _ := publishHTTP(t, srv.URL, "grades", "teacher", "hi", "wrong-token")
	if rUnknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown token status = %d, want 401", rUnknown.StatusCode)
	}
	if got := rUnknown.Header.Get("WWW-Authenticate"); got != "Bearer" {
		t.Fatalf("unknown token WWW-Authenticate = %q, want Bearer", got)
	}

	rForbidden, _ := publishHTTP(t, srv.URL, "orders", "teacher", "hi", "t-teacher")
	if rForbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed topic status = %d, want 403", rForbidden.StatusCode)
	}

	rOK, _ := publishHTTP(t, srv.URL, "grades", "teacher", "hi", "t-teacher")
	if rOK.StatusCode != http.StatusAccepted {
		t.Fatalf("allowed topic status = %d, want 202", rOK.StatusCode)
	}

	rAdmin, _ := publishHTTP(t, srv.URL, "orders", "admin", "all clear", "t-admin")
	if rAdmin.StatusCode != http.StatusAccepted {
		t.Fatalf("wildcard token status = %d, want 202", rAdmin.StatusCode)
	}

	rTopics, err := http.Get(srv.URL + "/topics")
	if err != nil {
		t.Fatalf("GET /topics: %v", err)
	}
	_ = rTopics.Body.Close()
	if rTopics.StatusCode != http.StatusOK {
		t.Fatalf("GET /topics status = %d, want 200", rTopics.StatusCode)
	}

	rStream, _, cancel := openStream(t, srv.URL, "grades", "")
	cancel()
	_ = rStream.Body.Close()
	if rStream.StatusCode != http.StatusOK {
		t.Fatalf("GET stream status = %d, want 200", rStream.StatusCode)
	}
}

func TestInvalidRequestsNeverCrash(t *testing.T) {
	_, srv, _ := newTestBroker(t, t.TempDir(), nil)
	client := &http.Client{Timeout: 5 * time.Second}

	cases := []struct {
		method string
		path   string
		body   string
		want   int
	}{
		{http.MethodPost, "/topics/grades/messages", "{bad json", http.StatusBadRequest},
		{http.MethodPost, "/topics/grades/messages", `{"sender":"a","body":""}`, http.StatusBadRequest},
		{http.MethodPost, "/topics/bad$topic/messages", `{"sender":"a","body":"hi"}`, http.StatusBadRequest},
		{http.MethodGet, "/topics/grades/messages", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/topics/grades/stream", "", http.StatusMethodNotAllowed},
		{http.MethodDelete, "/topics", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/unknown/path", "", http.StatusNotFound},
	}

	for _, tc := range cases {
		req, err := http.NewRequest(tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatalf("NewRequest %s %s: %v", tc.method, tc.path, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do %s %s: %v", tc.method, tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}

	rOK, _ := publishHTTP(t, srv.URL, "grades", "teacher", "still alive", "")
	if rOK.StatusCode != http.StatusAccepted {
		t.Fatalf("post-error publish status = %d, want 202", rOK.StatusCode)
	}
}

func TestLogLinesContainRequiredFields(t *testing.T) {
	_, srv, logBuf := newTestBroker(t, t.TempDir(), nil)

	resp, scan, cancel := openStream(t, srv.URL, "grades", "")
	defer cancel()
	defer resp.Body.Close()

	publishHTTP(t, srv.URL, "grades", "teacher", "logged msg", "")
	_ = readNextMessage(t, scan, 2*time.Second)

	logs := logBuf.String()
	for _, required := range []string{"REQUEST", "DELIVERY", "client=", "topic=grades", "id=1", "result=202 Accepted", "result=ok"} {
		if !strings.Contains(logs, required) {
			t.Fatalf("log missing %q:\n%s", required, logs)
		}
	}
}
