package voice

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// UIEvent drives the floating Alexa-style TV overlay in real time over SSE.
type UIEvent struct {
	Seq     uint64  `json:"seq"`
	State   string  `json:"state"`             // idle | listening | processing | done | error
	Layout  string  `json:"layout,omitempty"`  // pill | sidecard
	Label   string  `json:"label"`             // Primary text displayed on the bar or side card
	Subtext string  `json:"subtext,omitempty"` // Optional secondary caption
	Level   float64 `json:"level"`             // Normalized 0..1 live microphone amplitude
}

type UIHub struct {
	mu      sync.RWMutex
	current UIEvent
	subs    map[chan UIEvent]struct{}
	seq     atomic.Uint64
}

func NewUIHub() *UIHub {
	return &UIHub{
		current: UIEvent{State: "idle"},
		subs:    make(map[chan UIEvent]struct{}),
	}
}

func (h *UIHub) Publish(ev UIEvent) {
	ev.Seq = h.seq.Add(1)
	h.mu.Lock()
	h.current = ev
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			// Drop stale frame if subscriber is behind; keep newest.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
	h.mu.Unlock()
}

func (h *UIHub) Current() UIEvent {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.current
}

func (h *UIHub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

func (h *UIHub) subscribe() (chan UIEvent, UIEvent) {
	ch := make(chan UIEvent, 16)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	cur := h.current
	h.mu.Unlock()
	return ch, cur
}

func (h *UIHub) unsubscribe(ch chan UIEvent) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

func (h *UIHub) ServeState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(h.Current())
}

func (h *UIHub) ServeSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, cur := h.subscribe()
	defer h.unsubscribe(ch)

	writeEv := func(ev UIEvent) bool {
		raw, err := json.Marshal(ev)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !writeEv(cur) {
		return
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			if !writeEv(ev) {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
