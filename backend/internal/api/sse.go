package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
)

// event is one SSE message. Topic lets a client fan out to per-topic
// callbacks.
type event struct {
	Topic string `json:"topic"`
	Data  any    `json:"-"`
}

const clientBufSize = 32

type sseHub struct {
	mu      sync.Mutex
	clients map[chan event]struct{}
}

func newSSEHub() *sseHub {
	return &sseHub{clients: make(map[chan event]struct{})}
}

func (h *sseHub) subscribe() chan event {
	ch := make(chan event, clientBufSize)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *sseHub) unsubscribe(ch chan event) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
	close(ch)
}

// Broadcast sends data (merged with topic into one JSON object, matching the
// {"topic":"folder","done":3200,...} shape from the plan) to every client. A
// slow client that fills its buffer drops the event rather than blocking the
// producer — SSE progress is best-effort, never a source of truth.
func (h *sseHub) Broadcast(topic string, data map[string]any) {
	payload := map[string]any{"topic": topic}
	for k, v := range data {
		payload[k] = v
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- event{Topic: topic, Data: payload}:
		default:
		}
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := s.sse.subscribe()
	defer s.sse.unsubscribe(ch)

	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				return
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(evt.Data); err != nil {
				continue
			}
			b := bytes.TrimRight(buf.Bytes(), "\n")
			fmt.Fprintf(w, "event: progress\ndata: %s\n\n", b)
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
