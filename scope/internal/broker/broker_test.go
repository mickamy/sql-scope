package broker_test

import (
	"sync"
	"testing"
	"time"

	"github.com/mickamy/sql-scope/scope/event"
	"github.com/mickamy/sql-scope/scope/internal/broker"
)

func TestBroker_SingleSubscriber(t *testing.T) {
	t.Parallel()

	b := broker.New(16)
	ch, unsub := b.Subscribe()
	defer unsub()

	ev := event.Query{ID: "1", Op: event.OpQuery, Query: "SELECT 1"}
	b.Publish(ev)

	select {
	case got := <-ch:
		if got.ID != ev.ID {
			t.Errorf("got ID %q, want %q", got.ID, ev.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}
}

func TestBroker_MultipleSubscribers(t *testing.T) {
	t.Parallel()

	b := broker.New(16)

	const numSubs = 3
	channels := make([]<-chan event.Query, numSubs)
	unsubs := make([]func(), numSubs)
	for i := range numSubs {
		channels[i], unsubs[i] = b.Subscribe()
		defer unsubs[i]()
	}

	ev := event.Query{ID: "1", Op: event.OpExec}
	b.Publish(ev)

	for i, ch := range channels {
		select {
		case got := <-ch:
			if got.ID != ev.ID {
				t.Errorf("subscriber %d: got ID %q, want %q", i, got.ID, ev.ID)
			}
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d: timed out waiting for event", i)
		}
	}
}

func TestBroker_Unsubscribe(t *testing.T) {
	t.Parallel()

	b := broker.New(16)
	ch, unsub := b.Subscribe()

	if b.SubscriberCount() != 1 {
		t.Fatalf("subscriber count = %d, want 1", b.SubscriberCount())
	}

	unsub()

	if b.SubscriberCount() != 0 {
		t.Fatalf("subscriber count = %d, want 0", b.SubscriberCount())
	}

	// Channel should be closed.
	if _, ok := <-ch; ok {
		t.Error("expected channel to be closed")
	}
}

func TestBroker_UnsubscribeIdempotent(t *testing.T) {
	t.Parallel()

	b := broker.New(16)
	_, unsub := b.Subscribe()

	// Should not panic on double unsubscribe.
	unsub()
	unsub()
}

func TestBroker_SlowSubscriberDoesNotBlock(t *testing.T) {
	t.Parallel()

	b := broker.New(1) // buffer size 1
	_, unsub := b.Subscribe()
	defer unsub()

	// Fill the buffer.
	b.Publish(event.Query{ID: "1"})

	// This should not block even though the buffer is full.
	done := make(chan struct{})
	go func() {
		b.Publish(event.Query{ID: "2"})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on slow subscriber")
	}
}

func TestBroker_ConcurrentPublish(t *testing.T) {
	t.Parallel()

	b := broker.New(1024)
	ch, unsub := b.Subscribe()
	defer unsub()

	const numPublishers = 50
	var wg sync.WaitGroup
	wg.Add(numPublishers)

	for range numPublishers {
		go func() {
			defer wg.Done()
			b.Publish(event.Query{Op: event.OpQuery})
		}()
	}
	wg.Wait()

	received := 0
	for {
		select {
		case <-ch:
			received++
		default:
			if received != numPublishers {
				t.Errorf("received %d events, want %d", received, numPublishers)
			}
			return
		}
	}
}
