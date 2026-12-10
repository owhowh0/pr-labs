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

type messageQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []Message
	head   int
	closed bool
}

func newMessageQueue() *messageQueue {
	q := &messageQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *messageQueue) Push(msg Message) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.items = append(q.items, msg)
	q.cond.Signal()
	return true
}

func (q *messageQueue) Pop() (Message, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.head == len(q.items) && !q.closed {
		q.cond.Wait()
	}
	if q.head == len(q.items) && q.closed {
		return Message{}, false
	}
	msg := q.items[q.head]
	q.items[q.head] = Message{}
	q.head++
	if q.head == len(q.items) {
		q.items = nil
		q.head = 0
	} else if q.head > 64 && q.head*2 >= len(q.items) {
		remaining := make([]Message, len(q.items)-q.head)
		copy(remaining, q.items[q.head:])
		q.items = remaining
		q.head = 0
	}
	return msg, true
}

func (q *messageQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
}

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
	queue *messageQueue

	subMu       sync.Mutex
	subscribers map[string]map[*Subscriber]struct{}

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
		queue:       newMessageQueue(),
		subscribers: make(map[string]map[*Subscriber]struct{}),
		logOut:      logOut,
	}
	b.wg.Add(1)
	go b.deliveryLoop()
	return b
}

// Close stops accepting queued messages, drains the delivery worker, and closes
// all active subscriber streams.
func (b *Broker) Close() {
	b.closeOnce.Do(func() {
		b.queue.Close()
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
		msg, ok := b.queue.Pop()
		if !ok {
			return
		}
		b.deliverMessage(msg)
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
		b.queue.Push(m)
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
		subs = make(map[*Subscriber]struct{})
		b.subscribers[topic] = subs
	}
	subs[sub] = struct{}{}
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
