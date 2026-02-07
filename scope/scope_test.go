package scope_test

import (
	"testing"

	"github.com/mickamy/sql-scope/scope"
	"github.com/mickamy/sql-scope/scope/event"
)

func TestNew_StartsAndCloses(t *testing.T) {
	t.Parallel()

	s, err := scope.New(t.Context(), scope.WithPort(0))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if s.SubscriberCount() != 0 {
		t.Errorf("subscriber count = %d, want 0", s.SubscriberCount())
	}
}

func TestGenerateID_Sequential(t *testing.T) {
	t.Parallel()

	s, err := scope.New(t.Context(), scope.WithPort(0))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	id1 := s.GenerateID()
	id2 := s.GenerateID()

	if id1 == id2 {
		t.Errorf("expected unique IDs, got %q and %q", id1, id2)
	}
	if id1 != "q-1" {
		t.Errorf("first ID = %q, want %q", id1, "q-1")
	}
	if id2 != "q-2" {
		t.Errorf("second ID = %q, want %q", id2, "q-2")
	}
}

func TestPublish_DoesNotPanicWithoutSubscribers(t *testing.T) {
	t.Parallel()

	s, err := scope.New(t.Context(), scope.WithPort(0))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Should not panic.
	s.Publish(event.Query{ID: "q-1", Op: event.OpQuery})
}
