package core

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// TokenEntry defines a publisher's Bearer token and the topics it may publish to.
type TokenEntry struct {
	Token     string   `json:"token"`
	Publisher string   `json:"publisher"`
	Topics    []string `json:"topics"`

	allowedTopics map[string]struct{}
	allowAll      bool
}

// AllowsTopic reports whether the token is permitted to publish to topic.
func (e *TokenEntry) AllowsTopic(topic string) bool {
	if e.allowAll {
		return true
	}
	_, ok := e.allowedTopics[topic]
	return ok
}

// Authenticator validates Bearer tokens and per-topic publish permissions.
type Authenticator struct {
	entries []*TokenEntry
}

// LoadAuthenticator reads and validates a JSON array of TokenEntry records.
func LoadAuthenticator(path string) (*Authenticator, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read tokens file %q: %w", path, err)
	}

	var entries []*TokenEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("parse tokens file %q: %w", path, err)
	}

	seenTokens := make(map[string]struct{}, len(entries))
	for i, e := range entries {
		if e == nil {
			return nil, fmt.Errorf("token entry %d is null", i)
		}
		e.Token = strings.TrimSpace(e.Token)
		e.Publisher = strings.TrimSpace(e.Publisher)
		if e.Token == "" {
			return nil, fmt.Errorf("token entry %d has empty token", i)
		}
		if e.Publisher == "" {
			return nil, fmt.Errorf("token entry %d has empty publisher", i)
		}
		if _, dup := seenTokens[e.Token]; dup {
			return nil, fmt.Errorf("duplicate token at entry %d", i)
		}
		seenTokens[e.Token] = struct{}{}

		e.allowedTopics = make(map[string]struct{}, len(e.Topics))
		for _, t := range e.Topics {
			t = strings.TrimSpace(t)
			if t == "*" {
				e.allowAll = true
			} else if t != "" {
				e.allowedTopics[t] = struct{}{}
			}
		}
	}

	return &Authenticator{entries: entries}, nil
}

// Authenticate parses an Authorization: Bearer <token> header and validates it
// in constant time against configured tokens.
func (a *Authenticator) Authenticate(authHeader string) (*TokenEntry, bool) {
	parts := strings.SplitN(strings.TrimSpace(authHeader), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return nil, false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return nil, false
	}

	var matched *TokenEntry
	for _, entry := range a.entries {
		if subtle.ConstantTimeCompare([]byte(token), []byte(entry.Token)) == 1 {
			matched = entry
		}
	}
	if matched == nil {
		return nil, false
	}
	return matched, true
}
