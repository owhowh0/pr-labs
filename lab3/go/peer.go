package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxTextChars = 500
	maxPacketLen = 4096
)

// Message is the JSON payload carried inside each UDP datagram.
type Message struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	From  string `json:"from"`
	To    string `json:"to,omitempty"`
	Text  string `json:"text,omitempty"`
	Nonce string `json:"nonce,omitempty"`
	Data  string `json:"data,omitempty"`
}

// RemotePeer stores an online peer's unique ID, unicast address, and last heartbeat time.
type RemotePeer struct {
	ID       string
	Addr     *net.UDPAddr
	LastSeen time.Time
}

// Peer runs the P2P UDP LAN chat for one user.
type Peer struct {
	name      string
	id        string
	key       []byte
	bcastAddr *net.UDPAddr
	bcastConn *net.UDPConn
	peerConn  *net.UDPConn

	out   io.Writer
	outMu sync.Mutex

	logFile *os.File
	logMu   sync.Mutex

	mu     sync.Mutex
	peers  map[string]*RemotePeer
	joined bool
	taken  bool

	joinWait          time.Duration
	heartbeatInterval time.Duration
	peerTimeout       time.Duration
	tickInterval      time.Duration

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// defaultBroadcastIP finds the subnet broadcast IP of the active default-route LAN interface
// (falling back to the first active non-virtual broadcast interface, then 255.255.255.255).
func defaultBroadcastIP() net.IP {
	var preferredIP net.IP
	if probe, err := net.Dial("udp4", "8.8.8.8:80"); err == nil {
		if ua, ok := probe.LocalAddr().(*net.UDPAddr); ok {
			preferredIP = ua.IP.To4()
		}
		_ = probe.Close()
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		return net.IPv4bcast
	}

	virtualPrefixes := []string{"docker", "br-", "veth", "virbr", "tun", "tap", "tailscale", "wsl", "vbox", "vmnet"}
	var fallback net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagBroadcast == 0 {
			continue
		}
		lowerName := strings.ToLower(iface.Name)
		skip := false
		for _, prefix := range virtualPrefixes {
			if strings.HasPrefix(lowerName, prefix) {
				skip = true
				break
			}
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || len(ipNet.Mask) != 4 {
				continue
			}
			brd := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				brd[i] = ip4[i] | ^ipNet.Mask[i]
			}
			if preferredIP != nil && ip4.Equal(preferredIP) {
				return brd
			}
			if !skip && fallback == nil {
				fallback = brd
			}
		}
	}
	if fallback != nil {
		return fallback
	}
	return net.IPv4bcast
}

// NewPeer opens both UDP sockets and the datagram log file for one peer.
func NewPeer(name string, port int, passphrase string, bcastIP net.IP, logPath string) (*Peer, error) {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, " \t\r\n") {
		return nil, errors.New("invalid name (must be non-empty, no spaces, not start with '/')")
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid port (must be 1..65535)")
	}
	if passphrase == "" {
		return nil, errors.New("passphrase must not be empty")
	}
	if bcastIP == nil {
		bcastIP = defaultBroadcastIP()
	}

	bcastConn, err := openBroadcastSocket(port)
	if err != nil {
		return nil, err
	}
	peerConn, err := openPeerSocket(port)
	if err != nil {
		_ = bcastConn.Close()
		return nil, err
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		_ = bcastConn.Close()
		_ = peerConn.Close()
		return nil, err
	}

	rawID := make([]byte, 4)
	_, _ = rand.Read(rawID)

	return &Peer{
		name:              name,
		id:                hex.EncodeToString(rawID),
		key:               deriveKey(passphrase),
		bcastAddr:         &net.UDPAddr{IP: bcastIP, Port: port},
		bcastConn:         bcastConn,
		peerConn:          peerConn,
		out:               os.Stdout,
		logFile:           logFile,
		peers:             make(map[string]*RemotePeer),
		joinWait:          300 * time.Millisecond,
		heartbeatInterval: 5 * time.Second,
		peerTimeout:       15 * time.Second,
		tickInterval:      1 * time.Second,
		done:              make(chan struct{}),
	}, nil
}

// Start begins listening, checks name uniqueness with "join", and starts the heartbeat loop.
func (p *Peer) Start() error {
	p.wg.Add(2)
	go p.listenLoop(p.bcastConn, true)
	go p.listenLoop(p.peerConn, false)

	if err := p.sendJSON(Message{Type: "join", ID: p.id, From: p.name}, p.bcastAddr); err != nil {
		p.Close()
		return err
	}

	time.Sleep(p.joinWait)

	p.mu.Lock()
	if p.taken {
		p.mu.Unlock()
		p.Close()
		return fmt.Errorf("name %q is already in use", p.name)
	}
	p.joined = true
	p.mu.Unlock()

	_ = p.sendJSON(Message{Type: "alive", ID: p.id, From: p.name}, p.bcastAddr)

	p.wg.Add(1)
	go p.heartbeatLoop()
	return nil
}

// SendGeneral broadcasts a general-channel message (1..500 chars) in one datagram.
func (p *Peer) SendGeneral(text string) error {
	n := utf8.RuneCountInString(text)
	if n == 0 || n > maxTextChars {
		return fmt.Errorf("message must be 1..%d characters (got %d)", maxTextChars, n)
	}
	if err := p.sendJSON(Message{Type: "general", ID: p.id, From: p.name, Text: text}, p.bcastAddr); err != nil {
		return err
	}
	p.printLine(fmt.Sprintf("[general] %s: %s", p.name, text))
	return nil
}




func (p *Peer) SendSelf(text string) error {
	var targetAddr *net.UDPAddr
	targetAddr = p.peerConn.LocalAddr().(*net.UDPAddr)

	if err := p.sendJSON(Message{Type: "self", ID: p.id, From: p.name, Text: text}, targetAddr); err != nil {
		return err
	}
	p.printLine(fmt.Sprintf("[self] %s: %s", p.name, text))
	return nil

}


// SendPrivate encrypts and unicasts a private message directly to one online peer.
func (p *Peer) SendPrivate(to, text string) error {
	if to == p.name {
		return errors.New("cannot send private message to yourself")
	}
	n := utf8.RuneCountInString(text)
	if n == 0 || n > maxTextChars {
		return fmt.Errorf("message must be 1..%d characters (got %d)", maxTextChars, n)
	}

	p.mu.Lock()
	peer, ok := p.peers[to]
	var targetAddr *net.UDPAddr
	if ok {
		targetAddr = peer.Addr
	}
	p.mu.Unlock()

	if !ok {
		return fmt.Errorf("user %q is not online", to)
	}

	nonce, data, err := encryptMsg(p.key, text)
	if err != nil {
		return err
	}
	if err := p.sendJSON(Message{Type: "private", ID: p.id, From: p.name, To: to, Nonce: nonce, Data: data}, targetAddr); err != nil {
		return err
	}
	p.printLine(fmt.Sprintf("[private -> %s] %s: %s", to, p.name, text))
	return nil
}

// PrintUsers prints all currently online remote peers and their UDP endpoints.
func (p *Peer) PrintUsers() {
	p.mu.Lock()
	names := make([]string, 0, len(p.peers))
	addrs := make(map[string]string, len(p.peers))
	for name, info := range p.peers {
		names = append(names, name)
		addrs[name] = info.Addr.String()
	}
	p.mu.Unlock()

	sort.Strings(names)
	if len(names) == 0 {
		p.printLine("* No other users online.")
		return
	}
	p.printLine(fmt.Sprintf("* Online users (%d):", len(names)))
	for _, name := range names {
		p.printLine(fmt.Sprintf("  - %s (%s)", name, addrs[name]))
	}
}

// Quit announces "leave" to everybody and closes the peer.
func (p *Peer) Quit() {
	p.mu.Lock()
	wasJoined := p.joined
	p.mu.Unlock()

	if wasJoined {
		_ = p.sendJSON(Message{Type: "leave", ID: p.id, From: p.name}, p.bcastAddr)
	}
	p.Close()
}

// Close shuts down sockets, background goroutines, and the log file without sending "leave".
func (p *Peer) Close() {
	p.closeOnce.Do(func() {
		close(p.done)
		_ = p.bcastConn.Close()
		_ = p.peerConn.Close()
		p.wg.Wait()

		p.logMu.Lock()
		_ = p.logFile.Close()
		p.logFile = nil
		p.logMu.Unlock()
	})
}

func (p *Peer) sendJSON(msg Message, dst *net.UDPAddr) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if _, err := p.peerConn.WriteToUDP(raw, dst); err != nil {
		return err
	}
	p.writeLog("SEND", dst, msg.Type, len(raw))
	return nil
}

func (p *Peer) listenLoop(conn *net.UDPConn, isBcast bool) {
	defer p.wg.Done()
	// 65535-byte buffer captures full oversized datagrams so logs report exact byte size.
	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-p.done:
				return
			default:
				continue
			}
		}
		p.handlePacket(buf[:n], src, isBcast)
	}
}

func (p *Peer) handlePacket(raw []byte, src *net.UDPAddr, isBcast bool) {
	if len(raw) == 0 || len(raw) > maxPacketLen {
		p.writeLog("DROP", src, "bad_size", len(raw))
		return
	}

	var msg Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		p.writeLog("DROP", src, "bad_json", len(raw))
		return
	}
	if msg.ID == "" || msg.From == "" || strings.HasPrefix(msg.From, "/") || strings.ContainsAny(msg.From, " \t\r\n") {
		p.writeLog("DROP", src, "bad_header", len(raw))
		return
	}

	if isBcast {
		switch msg.Type {
		case "join", "alive", "leave", "general":
		case "here", "taken", "private":
			p.writeLog("DROP", src, "wrong_socket", len(raw))
			return
		default:
			p.writeLog("DROP", src, "unknown_type", len(raw))
			return
		}
	} else {
		switch msg.Type {
		case "here", "taken", "private":
		case "join", "alive", "leave", "general":
			p.writeLog("DROP", src, "wrong_socket", len(raw))
			return
		default:
			p.writeLog("DROP", src, "unknown_type", len(raw))
			return
		}
	}

	switch msg.Type {
	case "general":
		n := utf8.RuneCountInString(msg.Text)
		if !utf8.ValidString(msg.Text) || n == 0 || n > maxTextChars {
			p.writeLog("DROP", src, "bad_length", len(raw))
			return
		}
		p.writeLog("RECV", src, "general", len(raw))
		if msg.ID == p.id {
			return // ignore our own broadcast coming back
		}
		p.printLine(fmt.Sprintf("[general] %s: %s", msg.From, msg.Text))

	case "private":
		if msg.To != "" && msg.To != p.name {
			p.writeLog("DROP", src, "wrong_recipient", len(raw))
			return
		}
		plain, err := decryptMsg(p.key, msg.Nonce, msg.Data)
		if err != nil {
			p.writeLog("DROP", src, "decrypt_failed", len(raw))
			return
		}
		n := utf8.RuneCountInString(plain)
		if !utf8.ValidString(plain) || n == 0 || n > maxTextChars {
			p.writeLog("DROP", src, "bad_length", len(raw))
			return
		}
		p.writeLog("RECV", src, "private", len(raw))
		if msg.ID == p.id {
			return
		}
		p.printLine(fmt.Sprintf("[private] %s: %s", msg.From, plain))

	case "join":
		p.writeLog("RECV", src, "join", len(raw))
		if msg.ID == p.id {
			return
		}

		p.mu.Lock()
		if msg.From == p.name {
			if p.joined || p.id < msg.ID {
				p.mu.Unlock()
				_ = p.sendJSON(Message{Type: "taken", ID: p.id, From: p.name}, src)
				return
			}
			p.taken = true
			p.mu.Unlock()
			return
		}

		joinedNow := false
		if existing, ok := p.peers[msg.From]; !ok {
			p.peers[msg.From] = &RemotePeer{ID: msg.ID, Addr: src, LastSeen: time.Now()}
			joinedNow = p.joined
		} else if existing.ID == msg.ID {
			existing.Addr = src
			existing.LastSeen = time.Now()
		} else {
			p.mu.Unlock()
			return
		}
		replyHere := p.joined
		p.mu.Unlock()

		if joinedNow {
			p.printLine(fmt.Sprintf("* %s joined the chat", msg.From))
		}
		if replyHere {
			_ = p.sendJSON(Message{Type: "here", ID: p.id, From: p.name}, src)
		}

	case "taken":
		p.writeLog("RECV", src, "taken", len(raw))
		p.mu.Lock()
		if !p.joined && msg.From == p.name {
			p.taken = true
		}
		p.mu.Unlock()

	case "here":
		p.writeLog("RECV", src, "here", len(raw))
		if msg.ID == p.id {
			return
		}
		p.mu.Lock()
		if msg.From == p.name {
			if !p.joined {
				p.taken = true
			}
			p.mu.Unlock()
			return
		}
		if existing, ok := p.peers[msg.From]; !ok {
			p.peers[msg.From] = &RemotePeer{ID: msg.ID, Addr: src, LastSeen: time.Now()}
		} else if existing.ID == msg.ID {
			existing.Addr = src
			existing.LastSeen = time.Now()
		}
		p.mu.Unlock()

	case "alive":
		p.writeLog("RECV", src, "alive", len(raw))
		if msg.ID == p.id {
			return
		}

		p.mu.Lock()
		if msg.From == p.name {
			if !p.joined {
				p.taken = true
			}
			p.mu.Unlock()
			return
		}
		joinedNow := false
		if existing, ok := p.peers[msg.From]; !ok {
			p.peers[msg.From] = &RemotePeer{ID: msg.ID, Addr: src, LastSeen: time.Now()}
			joinedNow = p.joined
		} else if existing.ID == msg.ID {
			existing.Addr = src
			existing.LastSeen = time.Now()
		}
		p.mu.Unlock()

		if joinedNow {
			p.printLine(fmt.Sprintf("* %s joined the chat", msg.From))
		}

	case "leave":
		p.writeLog("RECV", src, "leave", len(raw))
		p.mu.Lock()
		leftNow := false
		if existing, ok := p.peers[msg.From]; ok && existing.ID == msg.ID {
			delete(p.peers, msg.From)
			leftNow = true
		}
		p.mu.Unlock()

		if leftNow {
			p.printLine(fmt.Sprintf("* %s left the chat", msg.From))
		}
	}
}

func (p *Peer) heartbeatLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(p.tickInterval)
	defer ticker.Stop()

	lastAlive := time.Now()
	for {
		select {
		case <-p.done:
			return
		case now := <-ticker.C:
			if now.Sub(lastAlive) >= p.heartbeatInterval {
				lastAlive = now
				_ = p.sendJSON(Message{Type: "alive", ID: p.id, From: p.name}, p.bcastAddr)
			}

			var expired []string
			p.mu.Lock()
			for name, info := range p.peers {
				if now.Sub(info.LastSeen) > p.peerTimeout {
					delete(p.peers, name)
					expired = append(expired, name)
				}
			}
			p.mu.Unlock()

			sort.Strings(expired)
			for _, name := range expired {
				p.printLine(fmt.Sprintf("* %s left the chat", name))
			}
		}
	}
}

func (p *Peer) printLine(line string) {
	p.outMu.Lock()
	defer p.outMu.Unlock()
	fmt.Fprintln(p.out, line)
}

func (p *Peer) writeLog(action string, addr *net.UDPAddr, kind string, size int) {
	p.logMu.Lock()
	defer p.logMu.Unlock()
	if p.logFile == nil {
		return
	}
	ep := "unknown"
	if addr != nil {
		ep = addr.String()
	}
	fmt.Fprintf(p.logFile, "%s | %s | %s | %s | %dB\n",
		time.Now().Format("2006-01-02 15:04:05.000"), action, ep, kind, size)
}
