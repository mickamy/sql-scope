package server_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/mickamy/sql-scope/scope/event"
	scopev1 "github.com/mickamy/sql-scope/scope/gen/scope/v1"
	"github.com/mickamy/sql-scope/scope/internal/broker"
	"github.com/mickamy/sql-scope/scope/internal/server"
)

func startServer(t *testing.T) (scopev1.ScopeServiceClient, *broker.Broker) {
	t.Helper()

	b := broker.New(100)
	srv := server.New(b)

	var lc net.ListenConfig
	lis, err := lc.Listen(t.Context(), "tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		_ = srv.Serve(lis)
	}()
	t.Cleanup(srv.GracefulStop)

	conn, err := grpc.NewClient(
		lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return scopev1.NewScopeServiceClient(conn), b
}

func waitForSubscriber(t *testing.T, ctx context.Context, b *broker.Broker, wantCount int) {
	t.Helper()

	deadline := time.After(3 * time.Second)
	for b.SubscriberCount() < wantCount {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %d subscriber(s), got %d", wantCount, b.SubscriberCount())
		case <-ctx.Done():
			t.Fatal("context cancelled while waiting for subscriber")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestWatch_ReceivesPublishedEvent(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	client, b := startServer(t)

	stream, err := client.Watch(ctx, &scopev1.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}

	waitForSubscriber(t, ctx, b, 1)

	now := time.Now()
	b.Publish(event.Query{
		ID:           "evt-1",
		Op:           event.OpQuery,
		Query:        "SELECT id, name FROM users WHERE id = $1",
		Args:         []string{"42"},
		StartTime:    now,
		Duration:     2300 * time.Microsecond,
		RowsAffected: 1,
		Callers: []event.Caller{
			{File: "repo.go", Line: 15, Function: "FindByID"},
		},
		TxID: "tx-abc",
	})

	resp, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}

	ev := resp.GetEvent()
	if ev.GetId() != "evt-1" {
		t.Errorf("got ID %q, want %q", ev.GetId(), "evt-1")
	}
	if ev.GetOp() != int32(event.OpQuery) {
		t.Errorf("got Op %d, want %d", ev.GetOp(), event.OpQuery)
	}
	if ev.GetQuery() != "SELECT id, name FROM users WHERE id = $1" {
		t.Errorf("got Query %q, want %q", ev.GetQuery(), "SELECT id, name FROM users WHERE id = $1")
	}
	if len(ev.GetArgs()) != 1 || ev.GetArgs()[0] != "42" {
		t.Errorf("got Args %v, want [42]", ev.GetArgs())
	}
	if ev.GetRowsAffected() != 1 {
		t.Errorf("got RowsAffected %d, want 1", ev.GetRowsAffected())
	}
	if len(ev.GetCallers()) != 1 {
		t.Fatalf("got %d callers, want 1", len(ev.GetCallers()))
	}
	c := ev.GetCallers()[0]
	if c.GetFile() != "repo.go" || c.GetLine() != 15 || c.GetFunction() != "FindByID" {
		t.Errorf("got caller %+v, want repo.go:15 FindByID", c)
	}
	if ev.GetTxId() != "tx-abc" {
		t.Errorf("got TxID %q, want %q", ev.GetTxId(), "tx-abc")
	}
}

func TestWatch_MultipleEvents(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	client, b := startServer(t)

	stream, err := client.Watch(ctx, &scopev1.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}

	waitForSubscriber(t, ctx, b, 1)

	for i := range 3 {
		b.Publish(event.Query{
			ID: fmt.Sprintf("evt-%d", i),
			Op: event.OpExec,
		})
	}

	for i := range 3 {
		resp, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("evt-%d", i)
		if got := resp.GetEvent().GetId(); got != want {
			t.Errorf("event %d: got ID %q, want %q", i, got, want)
		}
	}
}

func TestWatch_ClientCancelStopsStream(t *testing.T) {
	t.Parallel()

	cancelCtx, cancel := context.WithCancel(t.Context())
	client, b := startServer(t)

	stream, err := client.Watch(cancelCtx, &scopev1.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}

	waitForSubscriber(t, t.Context(), b, 1)

	b.Publish(event.Query{ID: "before-cancel", Op: event.OpQuery})
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}

	cancel()

	_, err = stream.Recv()
	if err == nil {
		t.Fatal("expected error after cancel, got nil")
	}
}
