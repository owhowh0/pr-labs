package core

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"
)

var (
	// ErrUnauthenticated indicates missing, malformed, or unknown credentials.
	ErrUnauthenticated = errors.New("valid Bearer token required")
	// ErrForbidden indicates valid credentials lacking permission for the topic.
	ErrForbidden = errors.New("token cannot publish to topic")
	// ErrInvalidInput indicates a malformed topic, sender, or body.
	ErrInvalidInput = errors.New("invalid input")
)

// Transport is implemented by each concrete protocol server (HTTP in Part 1, gRPC in Part 2).
type Transport interface {
	Serve(ln net.Listener) error
	Shutdown(ctx context.Context) error
}

// Message is a published message stored and forwarded by the broker.
type Message struct {
	ID     int64     `json:"id"`
	Topic  string    `json:"topic"`
	Sender string    `json:"sender"`
	Body   string    `json:"body"`
	Time   time.Time `json:"time"`
}

// TopicInfo summarizes a topic and its message count.
type TopicInfo struct {
	Topic string `json:"topic"`
	Size  int    `json:"size"`
}

// IsValidTopic reports whether topic is a non-empty, filesystem-safe identifier
// of at most 64 ASCII letters, digits, underscores, or hyphens.
func IsValidTopic(topic string) bool {
	if topic == "" || len(topic) > 64 {
		return false
	}
	for i := 0; i < len(topic); i++ {
		c := topic[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// NormalizeAddr trims whitespace and trailing slashes and prepends http://
// when no scheme is present.
func NormalizeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	addr = strings.TrimRight(addr, "/")
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = "http://" + addr
	}
	return addr
}

// StripScheme trims whitespace, removes http:// or https://, and strips trailing slashes.
func StripScheme(addr string) string {
	addr = strings.TrimSpace(addr)
	addr = strings.TrimPrefix(addr, "http://")
	addr = strings.TrimPrefix(addr, "https://")
	return strings.TrimRight(addr, "/")
}
