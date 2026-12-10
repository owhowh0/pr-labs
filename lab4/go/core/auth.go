package core

import (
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

	allowedTopics map[string]bool
	allowAll      bool
}

// AllowsTopic reports whether the token is permitted to publish to topic.
func (e *TokenEntry) AllowsTopic(topic string) bool {
	return e.allowAll || e.allowedTopics[topic]
}

// Authenticator validates Bearer tokens and per-topic publish permissions.
type Authenticator struct {
	tokens map[string]*TokenEntry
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

	tokens := make(map[string]*TokenEntry, len(entries))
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
		if _, dup := tokens[e.Token]; dup {
			return nil, fmt.Errorf("duplicate token at entry %d", i)
		}

		e.allowedTopics = make(map[string]bool, len(e.Topics))
		for _, t := range e.Topics {
			t = strings.TrimSpace(t)
			if t == "*" {
				e.allowAll = true
			} else if t != "" {
				e.allowedTopics[t] = true
			}
		}
		tokens[e.Token] = e
	}

	return &Authenticator{tokens: tokens}, nil
}

// Authenticate parses an Authorization: Bearer <token> header and looks up the token.
func (a *Authenticator) Authenticate(authHeader string) (*TokenEntry, bool) {
	parts := strings.SplitN(strings.TrimSpace(authHeader), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return nil, false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return nil, false
	}
	entry, ok := a.tokens[token]
	return entry, ok
}
