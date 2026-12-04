package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func freePort(t *testing.T) int {
	t.Helper()
	c, err := openPeerSocket(0)
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	_ = c.Close()
	return port
}

func waitFor(t *testing.T, d time.Duration, ok func() bool, msg string) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", msg)
}

func testPeer(t *testing.T, name string, port int, pass string) (*Peer, *syncBuf, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), name+".log")
	p, err := NewPeer(name, port, pass, net.IPv4(127, 255, 255, 255), logPath)
	if err != nil {
		t.Fatal(err)
	}
	buf := &syncBuf{}
	p.out = buf
	p.joinWait = 150 * time.Millisecond
	return p, buf, logPath
}

func TestChatTasks1To4(t *testing.T) {
	port := freePort(t)
	ana, outAna, logAna := testPeer(t, "Ana", port, "secret")
	ion, outIon, _ := testPeer(t, "Ion", port, "secret")
	maria, outMaria, logMaria := testPeer(t, "Maria", port, "secret")
	eve, outEve, logEve := testPeer(t, "Eve", port, "wrong")

	for _, p := range []*Peer{ana, ion, maria, eve} {
		if err := p.Start(); err != nil {
			t.Fatalf("Start(%s): %v", p.name, err)
		}
		defer p.Close()
	}

	waitFor(t, 2*time.Second, func() bool {
		ana.mu.Lock()
		defer ana.mu.Unlock()
		return len(ana.peers) == 3
	}, "Ana discovers Ion, Maria, Eve")

	// Task 1: General broadcast reaches all, author sees own once.
	if err := ana.SendGeneral("hello everyone"); err != nil {
		t.Fatal(err)
	}
	for _, buf := range []*syncBuf{outAna, outIon, outMaria} {
		waitFor(t, time.Second, func() bool {
			return strings.Contains(buf.String(), "[general] Ana: hello everyone")
		}, "general delivery")
	}
	time.Sleep(50 * time.Millisecond)
	if n := strings.Count(outAna.String(), "[general] Ana: hello everyone"); n != 1 {
		t.Fatalf("Ana saw own message %d times, want 1", n)
	}
	if err := ana.SendGeneral(strings.Repeat("a", 501)); err == nil {
		t.Fatal("expected error for >500 char message")
	}

	// Task 2: Duplicate name rejected.
	dup, _, _ := testPeer(t, "Ana", port, "secret")
	if err := dup.Start(); err == nil {
		dup.Close()
		t.Fatal("expected duplicate Ana to fail")
	}

	// Task 3 & 4: Encrypted private message goes only to Ion; Eve fails decryption and drops.
	if err := ana.SendPrivate("Ion", "see you at five"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return strings.Contains(outIon.String(), "[private] Ana: see you at five")
	}, "Ion receives private message")
	if strings.Contains(outMaria.String(), "see you at five") {
		t.Fatal("Maria saw private message")
	}
	mariaLog, _ := os.ReadFile(logMaria)
	if strings.Contains(string(mariaLog), "| private |") {
		t.Fatal("Maria received private datagram")
	}
	if err := ana.SendPrivate("Eve", "top secret"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		b, _ := os.ReadFile(logEve)
		return strings.Contains(string(b), "| DROP |") && strings.Contains(string(b), "decrypt_failed")
	}, "Eve drops wrong-key private message")
	if strings.Contains(outEve.String(), "top secret") {
		t.Fatal("Eve decrypted message with wrong key")
	}

	// 500 4-byte Unicode characters (emojis) must succeed over both general and encrypted private channels.
	longEmoji := strings.Repeat("🔥", 500)
	if err := ana.SendGeneral(longEmoji); err != nil {
		t.Fatalf("SendGeneral(500 emojis): %v", err)
	}
	waitFor(t, time.Second, func() bool {
		return strings.Contains(outIon.String(), "[general] Ana: "+longEmoji)
	}, "Ion receives 500-emoji general message")

	if err := ana.SendPrivate("Ion", longEmoji); err != nil {
		t.Fatalf("SendPrivate(500 emojis): %v", err)
	}
	waitFor(t, time.Second, func() bool {
		return strings.Contains(outIon.String(), "[private] Ana: "+longEmoji)
	}, "Ion receives 500-emoji private message")

	// Invalid garbage datagram, wrong-socket broadcast private, and 10000B oversized datagram are dropped with exact sizes.
	rawSock, _ := openPeerSocket(0)
	defer rawSock.Close()
	_, _ = rawSock.WriteToUDP([]byte("not-json"), ana.peerConn.LocalAddr().(*net.UDPAddr))
	_, _ = rawSock.WriteToUDP([]byte(`{"type":"private","id":"deadbeef","from":"Eve","to":"Ana","nonce":"AA==","data":"AA=="}`), ana.bcastAddr)
	_, _ = rawSock.WriteToUDP(bytes.Repeat([]byte("A"), 10000), ana.peerConn.LocalAddr().(*net.UDPAddr))
	waitFor(t, time.Second, func() bool {
		b, _ := os.ReadFile(logAna)
		s := string(b)
		return strings.Contains(s, "| DROP |") &&
			strings.Contains(s, "bad_json") &&
			strings.Contains(s, "wrong_socket") &&
			strings.Contains(s, "| bad_size | 10000B")
	}, "Ana drops invalid/wrong-socket/oversized datagrams with exact sizes")

	// /quit removes peer immediately.
	ion.Quit()
	waitFor(t, time.Second, func() bool {
		return strings.Contains(outAna.String(), "* Ion left the chat")
	}, "Ana sees Ion quit")
}

func TestPeerTimeout(t *testing.T) {
	port := freePort(t)
	watcher, outWatcher, _ := testPeer(t, "Watcher", port, "pass")
	watcher.heartbeatInterval = 80 * time.Millisecond
	watcher.peerTimeout = 250 * time.Millisecond
	watcher.tickInterval = 40 * time.Millisecond

	ghost, _, _ := testPeer(t, "Ghost", port, "pass")
	ghost.heartbeatInterval = 80 * time.Millisecond
	ghost.peerTimeout = 250 * time.Millisecond
	ghost.tickInterval = 40 * time.Millisecond

	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	if err := ghost.Start(); err != nil {
		t.Fatal(err)
	}

	waitFor(t, time.Second, func() bool {
		watcher.mu.Lock()
		defer watcher.mu.Unlock()
		return len(watcher.peers) == 1
	}, "Watcher sees Ghost")

	ghost.Close() // abrupt stop without /quit
	waitFor(t, 1500*time.Millisecond, func() bool {
		return strings.Contains(outWatcher.String(), "* Ghost left the chat")
	}, "Watcher expires silent Ghost")
}
