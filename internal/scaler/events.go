package scaler

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"kumox/internal/model"
)

const maxRecentEvents = 200

// EventHub stores recent ScalingEvents in a ring buffer and broadcasts new events to subscribers.
type EventHub struct {
	mu          sync.RWMutex
	events      []model.ScalingEvent
	subscribers map[chan model.ScalingEvent]struct{}
	seq         atomic.Uint64
}

// NewEventHub initializes an EventHub.
func NewEventHub() *EventHub {
	return &EventHub{
		events:      make([]model.ScalingEvent, 0, maxRecentEvents),
		subscribers: make(map[chan model.ScalingEvent]struct{}),
	}
}

// Publish records an event and fans it out non-blockingly to active subscribers.
func (h *EventHub) Publish(ev model.ScalingEvent) model.ScalingEvent {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if ev.ID == "" {
		n := h.seq.Add(1)
		ev.ID = fmt.Sprintf("evt-%d-%d", ev.Timestamp.UnixMilli(), n)
	}

	h.mu.Lock()
	if len(h.events) >= maxRecentEvents {
		copy(h.events, h.events[1:])
		h.events[len(h.events)-1] = ev
	} else {
		h.events = append(h.events, ev)
	}
	subs := make([]chan model.ScalingEvent, 0, len(h.subscribers))
	for ch := range h.subscribers {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
			// Drop for slow consumers to prevent blocking the control loop.
		}
	}
	return ev
}

// Recent returns a copy of the latest events (up to limit; <= 0 returns all stored).
func (h *EventHub) Recent(limit int) []model.ScalingEvent {
	h.mu.RLock()
	defer h.mu.RUnlock()

	total := len(h.events)
	if total == 0 {
		return nil
	}
	start := 0
	if limit > 0 && limit < total {
		start = total - limit
	}
	out := make([]model.ScalingEvent, total-start)
	copy(out, h.events[start:])
	return out
}

// Subscribe registers a buffered channel to receive future events.
func (h *EventHub) Subscribe() chan model.ScalingEvent {
	ch := make(chan model.ScalingEvent, 32)
	h.mu.Lock()
	h.subscribers[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

// Unsubscribe removes a subscriber channel and closes it.
func (h *EventHub) Unsubscribe(ch chan model.ScalingEvent) {
	h.mu.Lock()
	if _, ok := h.subscribers[ch]; ok {
		delete(h.subscribers, ch)
		close(ch)
	}
	h.mu.Unlock()
}
