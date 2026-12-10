package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type topicState struct {
	mu       sync.Mutex
	messages []Message
	nextID   int64
}

// Store persists per-topic messages to disk using atomic temp-file writes.
type Store struct {
	dataDir string
	mu      sync.RWMutex
	topics  map[string]*topicState
}

// NewStore initializes the store directory and reloads existing topic files.
func NewStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir %q: %w", dataDir, err)
	}

	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("read data dir %q: %w", dataDir, err)
	}

	topics := make(map[string]*topicState)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".tmp") || !strings.HasSuffix(name, ".json") {
			continue
		}

		topic := strings.TrimSuffix(name, ".json")
		if !IsValidTopic(topic) {
			continue
		}

		fullPath := filepath.Join(dataDir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read topic file %q: %w", fullPath, err)
		}

		var msgs []Message
		if err := json.Unmarshal(raw, &msgs); err != nil {
			return nil, fmt.Errorf("decode topic file %q: %w", fullPath, err)
		}

		var maxID int64
		for _, m := range msgs {
			if m.ID > maxID {
				maxID = m.ID
			}
		}

		topics[topic] = &topicState{
			messages: msgs,
			nextID:   maxID + 1,
		}
	}

	return &Store{
		dataDir: dataDir,
		topics:  topics,
	}, nil
}

// Append assigns the next sequential ID and UTC timestamp to a message,
// persists the topic atomically to disk, and invokes onCommit while holding
// the topic lock so delivery order matches ID order.
func (s *Store) Append(topic, sender, body string, onCommit func(Message)) (Message, error) {
	ts := s.getOrCreateTopic(topic)

	ts.mu.Lock()
	defer ts.mu.Unlock()

	msg := Message{
		ID:     ts.nextID,
		Topic:  topic,
		Sender: sender,
		Body:   body,
		Time:   time.Now().UTC(),
	}

	nextMsgs := make([]Message, len(ts.messages)+1)
	copy(nextMsgs, ts.messages)
	nextMsgs[len(ts.messages)] = msg

	finalPath := filepath.Join(s.dataDir, topic+".json")
	if err := saveTopicAtomic(s.dataDir, topic, finalPath, nextMsgs); err != nil {
		return Message{}, err
	}

	ts.messages = nextMsgs
	ts.nextID++

	if onCommit != nil {
		onCommit(msg)
	}

	return msg, nil
}

// ListTopics returns all non-empty topics sorted alphabetically with their sizes.
func (s *Store) ListTopics() []TopicInfo {
	s.mu.RLock()
	snapshot := make(map[string]*topicState, len(s.topics))
	for name, ts := range s.topics {
		snapshot[name] = ts
	}
	s.mu.RUnlock()

	result := make([]TopicInfo, 0, len(snapshot))
	for name, ts := range snapshot {
		ts.mu.Lock()
		size := len(ts.messages)
		ts.mu.Unlock()
		if size > 0 {
			result = append(result, TopicInfo{
				Topic: name,
				Size:  size,
			})
		}
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Topic < result[j].Topic
	})

	return result
}

func (s *Store) getOrCreateTopic(topic string) *topicState {
	s.mu.RLock()
	ts, ok := s.topics[topic]
	s.mu.RUnlock()
	if ok {
		return ts
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if ts, ok = s.topics[topic]; ok {
		return ts
	}
	ts = &topicState{nextID: 1}
	s.topics[topic] = ts
	return ts
}

func saveTopicAtomic(dataDir, topic, finalPath string, msgs []Message) error {
	encoded, err := json.MarshalIndent(msgs, "", "  ")
	if err != nil {
		return fmt.Errorf("encode topic %q: %w", topic, err)
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dataDir, topic+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %q: %w", topic, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %q: %w", topic, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file for %q: %w", topic, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %q: %w", topic, err)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return fmt.Errorf("rename temp file for %q: %w", topic, err)
	}
	cleanup = false
	return nil
}
