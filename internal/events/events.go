// Package events separates committed business changes from rendering.
//
// A producer publishes an event only after its state change has been written.
// The dispatcher delivers each event once, so a retried producer call cannot
// repeat a side effect for the same delivery. Sinks are in-process consumers;
// future plugin runtimes can adapt this interface without exposing storage.
package events

import (
	"crypto/rand"
	"log"
	"sync"
	"time"
)

const (
	ThemeActivated       = "theme.activated"
	ThemeDeactivated     = "theme.deactivated"
	ThemeSettingsUpdated = "theme.settings.updated"
	PostPublished        = "post.published"
	PostUpdated          = "post.updated"
	PostUnpublished      = "post.unpublished"
	PagePublished        = "page.published"
	PageUpdated          = "page.updated"
	PageRemoved          = "page.removed"
	maxDelivered         = 8192
)

// Event identifies one committed change. ResourceID and Revision let a
// consumer deduplicate state it may already have; ID identifies this delivery.
type Event struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	ResourceID string `json:"resourceId"`
	// PreviousID is present when a committed rename keeps the resource
	// identity, for example a standalone page whose public slug changed.
	PreviousID string    `json:"previousId,omitempty"`
	Revision   string    `json:"revision"`
	OccurredAt time.Time `json:"occurredAt"`
}

// New builds an event for a committed resource. Callers must not use it for
// validation, previews, or failed writes.
func New(kind, resourceID, revision string) Event {
	return Event{ID: rand.Text(), Type: kind, ResourceID: resourceID, Revision: revision, OccurredAt: time.Now().UTC()}
}

// NewWithPrevious marks a rename that preserves the resource identity. The
// resource ID is the committed identifier; PreviousID is the superseded one.
func NewWithPrevious(kind, resourceID, previousID, revision string) Event {
	event := New(kind, resourceID, revision)
	event.PreviousID = previousID
	return event
}

// Sink receives committed events. Deliveries are synchronous and ordered, so
// a slow sink delays the response; keep handlers short and move network work
// to the consumer's own queue. A panic is contained and never fails a request.
type Sink interface {
	Receive(Event)
}

type Dispatcher struct {
	mu        sync.Mutex
	sinks     []Sink
	delivered map[string]bool
	order     []string
}

func NewDispatcher() *Dispatcher {
	return &Dispatcher{delivered: make(map[string]bool)}
}

// Subscribe adds a sink. Subscribers see events published after registration.
func (d *Dispatcher) Subscribe(sink Sink) {
	if sink == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sinks = append(d.sinks, sink)
}

// Publish delivers a committed event once. It returns false for a duplicated
// delivery or an invalid event. Each sink is isolated from the others.
func (d *Dispatcher) Publish(event Event) bool {
	if event.ID == "" || event.Type == "" || event.ResourceID == "" || event.Revision == "" {
		return false
	}
	d.mu.Lock()
	if d.delivered[event.ID] {
		d.mu.Unlock()
		return false
	}
	d.delivered[event.ID] = true
	d.order = append(d.order, event.ID)
	if len(d.order) > maxDelivered {
		delete(d.delivered, d.order[0])
		d.order = d.order[1:]
	}
	sinks := append([]Sink(nil), d.sinks...)
	d.mu.Unlock()

	for _, sink := range sinks {
		deliver(sink, event)
	}
	return true
}

func deliver(sink Sink, event Event) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("event sink panic for %s: %v", event.Type, recovered)
		}
	}()
	sink.Receive(event)
}
