package daemon

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

type stateEvent struct {
	Type   string `json:"type"`
	Seq    uint64 `json:"seq,omitempty"`
	Reason string `json:"reason,omitempty"`
	TS     string `json:"ts,omitempty"`
}

// eventHub broadcasts debounced daemon state-change notifications over
// GET /v1/events so PVM Desktop can refresh reactively instead of polling.
type eventHub struct {
	mu            sync.Mutex
	seq           uint64
	subs          map[chan stateEvent]struct{}
	pendingReason string
	timer         *time.Timer
	debounce      time.Duration
}

func newEventHub() *eventHub {
	return &eventHub{
		subs:     make(map[chan stateEvent]struct{}),
		debounce: 150 * time.Millisecond,
	}
}

func (h *eventHub) subscribe() (uint64, chan stateEvent, func()) {
	ch := make(chan stateEvent, 4)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	seq := h.seq
	h.mu.Unlock()
	return seq, ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *eventHub) notify(reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pendingReason = reason
	if h.timer != nil {
		return
	}
	d := h.debounce
	if d <= 0 {
		d = 150 * time.Millisecond
	}
	h.timer = time.AfterFunc(d, h.flush)
}

func (h *eventHub) flush() {
	h.mu.Lock()
	h.timer = nil
	h.seq++
	ev := stateEvent{
		Type:   "state",
		Seq:    h.seq,
		Reason: h.pendingReason,
		TS:     time.Now().UTC().Format(time.RFC3339Nano),
	}
	h.pendingReason = ""
	subs := make([]chan stateEvent, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *Server) eventHubLocked() *eventHub {
	s.eventsOnce.Do(func() {
		if s.events == nil {
			s.events = newEventHub()
		}
	})
	return s.events
}

func (s *Server) notifyState(reason string) {
	s.eventHubLocked().notify(reason)
}

func (s *Server) stateNotifyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
		s.notifyState(r.Method + " " + r.URL.Path)
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	hub := s.eventHubLocked()
	seq, ch, unsub := hub.subscribe()
	defer unsub()

	if err := enc.Encode(stateEvent{
		Type:   "state",
		Seq:    seq,
		Reason: "connected",
		TS:     time.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return
	}
	_ = rc.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			if err := enc.Encode(ev); err != nil {
				return
			}
			_ = rc.Flush()
		case <-ping.C:
			if err := enc.Encode(stateEvent{Type: "ping"}); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}
