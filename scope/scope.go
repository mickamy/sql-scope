package scope

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"

	"github.com/mickamy/sql-scope/scope/event"
	"github.com/mickamy/sql-scope/scope/internal/broker"
	"github.com/mickamy/sql-scope/scope/internal/server"
)

const defaultPort = 9091

// Option configures a Scope.
type Option func(*Scope)

// WithPort sets the port for the internal gRPC server.
func WithPort(port int) Option {
	return func(s *Scope) {
		s.port = port
	}
}

// Scope manages the lifecycle of the event broker and internal gRPC server
// that exposes captured query events to TUI clients.
type Scope struct {
	port     int
	broker   *broker.Broker
	server   *server.Server
	serverCh chan error
	nextID   atomic.Uint64
}

// New creates a new Scope and starts the internal gRPC server.
func New(ctx context.Context, opts ...Option) (*Scope, error) {
	s := &Scope{
		port:     defaultPort,
		broker:   broker.New(1024),
		serverCh: make(chan error, 1),
	}
	for _, opt := range opts {
		opt(s)
	}

	s.server = server.New(s.broker)

	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", fmt.Sprintf(":%d", s.port))
	if err != nil {
		return nil, fmt.Errorf("sql-scope: failed to listen on port %d: %w", s.port, err)
	}

	go func() {
		s.serverCh <- s.server.Serve(lis)
	}()

	return s, nil
}

// Publish sends a query event to all connected subscribers.
func (s *Scope) Publish(ev event.Query) {
	s.broker.Publish(ev)
}

// GenerateID returns a unique sequential ID for a query event.
func (s *Scope) GenerateID() string {
	id := s.nextID.Add(1)
	return fmt.Sprintf("q-%d", id)
}

// Subscribe returns a channel that receives published events
// and an unsubscribe function.
func (s *Scope) Subscribe() (<-chan event.Query, func()) {
	return s.broker.Subscribe()
}

// SubscriberCount returns the number of active Watch subscribers.
func (s *Scope) SubscriberCount() int {
	return s.broker.SubscriberCount()
}

// Err returns a channel that receives the server's exit error.
// It is nil if the server is still running.
func (s *Scope) Err() <-chan error {
	return s.serverCh
}

// Close stops the internal gRPC server.
func (s *Scope) Close() {
	s.server.GracefulStop()
}
