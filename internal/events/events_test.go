package events

import (
	"testing"
)

type recorded struct {
	events []Event
	panic  bool
}

func (r *recorded) Receive(event Event) {
	r.events = append(r.events, event)
	if r.panic {
		panic("sink failure")
	}
}

func TestPublishDeliversOnceAndIsolatesSinks(t *testing.T) {
	d := NewDispatcher()
	first, second := &recorded{}, &recorded{panic: true}
	d.Subscribe(first)
	d.Subscribe(second)
	event := New(PostPublished, "0123456789abcdef0123456789abcdef", "revision")
	if !d.Publish(event) {
		t.Fatal("first delivery rejected")
	}
	if d.Publish(event) {
		t.Fatal("duplicate delivery accepted")
	}
	if len(first.events) != 1 || first.events[0].ID != event.ID || first.events[0].Type != PostPublished {
		t.Fatalf("first sink: %+v", first.events)
	}
	if len(second.events) != 1 {
		t.Fatalf("second sink: %+v", second.events)
	}
	for _, invalid := range []Event{{}, {ID: "id", Type: "type", Revision: "rev"}, {ID: "id", Type: "type", ResourceID: "resource"}} {
		if d.Publish(invalid) {
			t.Fatalf("invalid event accepted: %+v", invalid)
		}
	}
}

func TestEventIdentityAndTime(t *testing.T) {
	first := New(ThemeActivated, "journal", "1.0.0")
	second := New(ThemeActivated, "journal", "1.0.0")
	if first.ID == "" || first.ID == second.ID {
		t.Fatal("event IDs must identify deliveries")
	}
	if first.Type != ThemeActivated || first.ResourceID != "journal" || first.Revision != "1.0.0" || first.OccurredAt.IsZero() {
		t.Fatalf("event fields: %+v", first)
	}
}
