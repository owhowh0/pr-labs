package httpbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"messagebroker/core"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxPublishBodyBytes = 1 << 20 // 1 MiB
	streamWriteTimeout  = 5 * time.Second
)

// PublishRequest is the JSON payload accepted by POST /topics/{topic}/messages.
type PublishRequest struct {
	Sender string `json:"sender"`
	Body   string `json:"body"`
}

// ErrorResponse is the JSON body returned on HTTP errors.
type ErrorResponse struct {
	Error string `json:"error"`
}

// Server adapts *core.Broker to HTTP/1.1 REST + streaming, implementing core.Transport.
type Server struct {
	*core.Broker
	httpServer *http.Server
}

// NewServer constructs an HTTP transport wrapping the shared core.Broker.
func NewServer(b *core.Broker) *Server {
	s := &Server{Broker: b}
	s.httpServer = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Serve accepts HTTP connections on ln until shutdown or error.
func (s *Server) Serve(ln net.Listener) error {
	err := s.httpServer.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

// ServeHTTP routes HTTP requests for /topics, /topics/{topic}/messages, and /topics/{topic}/stream.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			s.LogRequest(r.RemoteAddr, "-", "-", fmt.Sprintf("500 Internal Server Error (panic: %v)", rec))
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal server error"})
		}
	}()

	parts := splitRoute(r.URL.Path)
	switch {
	case len(parts) == 1 && parts[0] == "topics":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			s.writeError(w, r, "-", "-", http.StatusMethodNotAllowed, "method not allowed; use GET")
			return
		}
		s.handleListTopics(w, r)

	case len(parts) == 3 && parts[0] == "topics" && parts[2] == "messages":
		topic := parts[1]
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.writeError(w, r, topic, "-", http.StatusMethodNotAllowed, "method not allowed; use POST")
			return
		}
		s.handlePublish(w, r, topic)

	case len(parts) == 3 && parts[0] == "topics" && parts[2] == "stream":
		topic := parts[1]
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			s.writeError(w, r, topic, "-", http.StatusMethodNotAllowed, "method not allowed; use GET")
			return
		}
		s.handleStream(w, r, topic)

	default:
		s.writeError(w, r, "-", "-", http.StatusNotFound, "not found")
	}
}

func splitRoute(rawPath string) []string {
	trimmed := strings.TrimPrefix(rawPath, "/")
	if trimmed == "topics/" {
		return []string{"topics"}
	}
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func (s *Server) handleListTopics(w http.ResponseWriter, r *http.Request) {
	topics := s.ListTopics()
	writeJSON(w, http.StatusOK, topics)
	s.LogRequest(r.RemoteAddr, "-", "-", "200 OK")
}

func (s *Server) handlePublish(w http.ResponseWriter, r *http.Request, topic string) {
	entry, err := s.Authorize(r.Header.Get("Authorization"), topic)
	if err != nil {
		if errors.Is(err, core.ErrUnauthenticated) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			s.writeError(w, r, topic, "-", http.StatusUnauthorized, "unauthorized: valid Bearer token required")
			return
		}
		if errors.Is(err, core.ErrForbidden) {
			s.writeError(w, r, topic, "-", http.StatusForbidden, "forbidden: token cannot publish to topic "+topic)
			return
		}
		s.writeError(w, r, topic, "-", http.StatusInternalServerError, err.Error())
		return
	}

	if !core.IsValidTopic(topic) {
		s.writeError(w, r, topic, "-", http.StatusBadRequest, "invalid topic name")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPublishBodyBytes)
	dec := json.NewDecoder(r.Body)
	var req PublishRequest
	if err := dec.Decode(&req); err != nil {
		s.writeError(w, r, topic, "-", http.StatusBadRequest, "invalid JSON body")
		return
	}
	if dec.More() {
		s.writeError(w, r, topic, "-", http.StatusBadRequest, "unexpected trailing JSON data")
		return
	}

	msg, err := s.PublishAuthorized(entry, topic, req.Sender, req.Body)
	if err != nil {
		if errors.Is(err, core.ErrInvalidInput) {
			s.writeError(w, r, topic, "-", http.StatusBadRequest, err.Error())
			return
		}
		s.writeError(w, r, topic, "-", http.StatusInternalServerError, "failed to store message")
		return
	}

	writeJSON(w, http.StatusAccepted, msg)
	s.LogRequest(r.RemoteAddr, topic, strconv.FormatInt(msg.ID, 10), "202 Accepted")
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request, topic string) {
	sub, err := s.Subscribe(topic, r.RemoteAddr)
	if err != nil {
		s.writeError(w, r, topic, "-", http.StatusBadRequest, "invalid topic name")
		return
	}
	defer s.Unsubscribe(sub)

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, r, topic, "-", http.StatusInternalServerError, "streaming unsupported")
		return
	}

	sse := strings.Contains(r.Header.Get("Accept"), "text/event-stream")

	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	if sse {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	s.LogRequest(r.RemoteAddr, topic, "-", "200 OK (stream opened)")

	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			s.LogRequest(r.RemoteAddr, topic, "-", "stream closed by client")
			return

		case msg, open := <-sub.Messages():
			if !open {
				return
			}

			encoded, err := json.Marshal(msg)
			if err != nil {
				s.LogDelivery(sub.Client(), msg.Topic, msg.ID, fmt.Sprintf("failed: %v", err))
				return
			}

			var payload []byte
			if sse {
				payload = append([]byte("data: "), encoded...)
				payload = append(payload, '\n', '\n')
			} else {
				payload = append(encoded, '\n')
			}

			_ = rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
			_, writeErr := w.Write(payload)
			if writeErr == nil {
				flusher.Flush()
			}
			_ = rc.SetWriteDeadline(time.Time{})

			if writeErr != nil || r.Context().Err() != nil {
				errMsg := "client disconnected"
				if writeErr != nil {
					errMsg = writeErr.Error()
				}
				s.LogDelivery(sub.Client(), msg.Topic, msg.ID, "failed: "+errMsg)
				return
			}

			s.LogDelivery(sub.Client(), msg.Topic, msg.ID, "ok")
		}
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, topic, id string, status int, message string) {
	writeJSON(w, status, ErrorResponse{Error: message})
	s.LogRequest(r.RemoteAddr, topic, id, fmt.Sprintf("%d %s (%s)", status, http.StatusText(status), message))
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
