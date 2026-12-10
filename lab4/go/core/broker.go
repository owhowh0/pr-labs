package core

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SubscriberBufferSize is the per-subscriber queue capacity before slow-client eviction.
const SubscriberBufferSize = 256

// Subscriber represents an active topic stream consumer.
type Subscriber struct {
	topic     string
	client    string
	ch        chan Message
	closeOnce sync.Once
}

// Messages returns the read-only delivery channel for this subscriber.
func (s *Subscriber) Messages() <-chan Message {
	return s.ch
}

// Topic returns the subscribed topic name.
func (s *Subscriber) Topic() string {
	return s.topic
}

// Client returns the remote client address recorded for logging.
func (s *Subscriber) Client() string {
	return s.client
}

func (s *Subscriber) close() {
	s.closeOnce.Do(func() {
		close(s.ch)
	})
}

// Broker is the protocol-agnostic publish/subscribe core reused by HTTP and gRPC transports.
type Broker struct {
	store *Store
	auth  *Authenticator
	queue chan Message
	done  chan struct{}

	subMu       sync.Mutex
	subscribers map[string]map[*Subscriber]bool

	logMu  sync.Mutex
	logOut io.Writer

	wg        sync.WaitGroup
	closeOnce sync.Once
}

// NewBroker constructs a Broker and starts its background delivery goroutine.
func NewBroker(store *Store, auth *Authenticator, logOut io.Writer) *Broker {
	if logOut == nil {
		logOut = io.Discard
	}
	b := &Broker{
		store:       store,
		auth:        auth,
		queue:       make(chan Message, 1024),
		done:        make(chan struct{}),
		subscribers: make(map[string]map[*Subscriber]bool),
		logOut:      logOut,
	}
	b.wg.Add(1)
	go b.deliveryLoop()
	return b
}

// Close stops the delivery worker and closes all active subscriber streams.
func (b *Broker) Close() {
	b.closeOnce.Do(func() {
		close(b.done)
		b.wg.Wait()

		b.subMu.Lock()
		for topic, subs := range b.subscribers {
			for sub := range subs {
				sub.close()
			}
			delete(b.subscribers, topic)
		}
		b.subMu.Unlock()
	})
}

func (b *Broker) deliveryLoop() {
	defer b.wg.Done()
	for {
		select {
		case <-b.done:
			return
		case msg := <-b.queue:
			b.deliverMessage(msg)
		}
	}
}

func (b *Broker) deliverMessage(msg Message) {
	var evicted []*Subscriber

	b.subMu.Lock()
	if subs, ok := b.subscribers[msg.Topic]; ok {
		for sub := range subs {
			select {
			case sub.ch <- msg:
			default:
				delete(subs, sub)
				sub.close()
				evicted = append(evicted, sub)
			}
		}
		if len(subs) == 0 {
			delete(b.subscribers, msg.Topic)
		}
	}
	b.subMu.Unlock()

	for _, sub := range evicted {
		b.LogDelivery(sub.client, msg.Topic, msg.ID, "failed: subscriber buffer full (evicted)")
	}
}

// Authorize checks Bearer authentication and per-topic publish permission.
func (b *Broker) Authorize(authHeader, topic string) (*TokenEntry, error) {
	if b.auth == nil {
		return nil, nil
	}
	entry, ok := b.auth.Authenticate(authHeader)
	if !ok {
		return nil, ErrUnauthenticated
	}
	if !entry.AllowsTopic(topic) {
		return nil, fmt.Errorf("%w: %s", ErrForbidden, topic)
	}
	return entry, nil
}

// PublishAuthorized validates topic/sender/body, persists the message, and queues delivery.
func (b *Broker) PublishAuthorized(entry *TokenEntry, topic, sender, body string) (Message, error) {
	if !IsValidTopic(topic) {
		return Message{}, fmt.Errorf("%w: invalid topic name", ErrInvalidInput)
	}
	sender = strings.TrimSpace(sender)
	if sender == "" && entry != nil {
		sender = entry.Publisher
	}
	body = strings.TrimSpace(body)
	if sender == "" || body == "" {
		return Message{}, fmt.Errorf("%w: sender and body are required", ErrInvalidInput)
	}

	return b.store.Append(topic, sender, body, func(m Message) {
		select {
		case b.queue <- m:
		case <-b.done:
		}
	})
}

// Publish authorizes, validates, persists, and queues a message.
func (b *Broker) Publish(authHeader, topic, sender, body string) (Message, error) {
	entry, err := b.Authorize(authHeader, topic)
	if err != nil {
		return Message{}, err
	}
	return b.PublishAuthorized(entry, topic, sender, body)
}

// Subscribe validates topic and registers an active subscriber stream.
func (b *Broker) Subscribe(topic, client string) (*Subscriber, error) {
	if !IsValidTopic(topic) {
		return nil, fmt.Errorf("%w: invalid topic name", ErrInvalidInput)
	}
	sub := &Subscriber{
		topic:  topic,
		client: client,
		ch:     make(chan Message, SubscriberBufferSize),
	}
	b.subMu.Lock()
	subs, ok := b.subscribers[topic]
	if !ok {
		subs = make(map[*Subscriber]bool)
		b.subscribers[topic] = subs
	}
	subs[sub] = true
	b.subMu.Unlock()
	return sub, nil
}

// Unsubscribe removes and closes a subscriber stream.
func (b *Broker) Unsubscribe(sub *Subscriber) {
	b.subMu.Lock()
	if subs, ok := b.subscribers[sub.topic]; ok {
		delete(subs, sub)
		if len(subs) == 0 {
			delete(b.subscribers, sub.topic)
		}
	}
	sub.close()
	b.subMu.Unlock()
}

// ListTopics returns all non-empty topics sorted alphabetically.
func (b *Broker) ListTopics() []TopicInfo {
	return b.store.ListTopics()
}

// SubscriberCount returns the number of active subscribers for topic.
func (b *Broker) SubscriberCount(topic string) int {
	b.subMu.Lock()
	defer b.subMu.Unlock()
	return len(b.subscribers[topic])
}

// LogRequest writes a structured REQUEST log line.
func (b *Broker) LogRequest(client, topic, id, result string) {
	b.writeLogLine("REQUEST", client, topic, id, result)
}

// LogDelivery writes a structured DELIVERY log line.
func (b *Broker) LogDelivery(client, topic string, id int64, result string) {
	b.writeLogLine("DELIVERY", client, topic, strconv.FormatInt(id, 10), result)
}

func (b *Broker) writeLogLine(kind, client, topic, id, result string) {
	if client == "" {
		client = "-"
	}
	if topic == "" {
		topic = "-"
	}
	if id == "" {
		id = "-"
	}

	b.logMu.Lock()
	defer b.logMu.Unlock()
	fmt.Fprintf(
		b.logOut,
		"%s | %s | client=%s | topic=%s | id=%s | result=%s\n",
		time.Now().Format("2006-01-02 15:04:05.000"),
		kind,
		client,
		topic,
		id,
		result,
	)
}
