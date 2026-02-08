package server

import (
	"fmt"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mickamy/sql-scope/scope/event"
	scopev1 "github.com/mickamy/sql-scope/scope/gen/scope/v1"
	"github.com/mickamy/sql-scope/scope/internal/broker"
)

// Server exposes a gRPC ScopeService for TUI clients to connect to.
type Server struct {
	grpcServer *grpc.Server
}

// New creates a new Server backed by the given Broker.
func New(b *broker.Broker) *Server {
	gs := grpc.NewServer()
	svc := &scopeService{broker: b}
	scopev1.RegisterScopeServiceServer(gs, svc)

	return &Server{grpcServer: gs}
}

// Serve starts the gRPC server on the given listener.
func (s *Server) Serve(lis net.Listener) error {
	if err := s.grpcServer.Serve(lis); err != nil {
		return fmt.Errorf("grpc serve: %w", err)
	}
	return nil
}

// Stop immediately stops the server, closing all active connections.
func (s *Server) Stop() {
	s.grpcServer.Stop()
}

// GracefulStop gracefully stops the server.
func (s *Server) GracefulStop() {
	s.grpcServer.GracefulStop()
}

type scopeService struct {
	scopev1.UnimplementedScopeServiceServer

	broker *broker.Broker
}

func (s *scopeService) Watch(_ *scopev1.WatchRequest, stream grpc.ServerStreamingServer[scopev1.WatchResponse]) error {
	ch, unsub := s.broker.Subscribe()
	defer unsub()

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("watch stream: %w", ctx.Err())
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(&scopev1.WatchResponse{
				Event: queryToProto(ev),
			}); err != nil {
				return fmt.Errorf("watch stream send: %w", err)
			}
		}
	}
}

func queryToProto(q event.Query) *scopev1.QueryEvent {
	callers := make([]*scopev1.Caller, len(q.Callers))
	for i, c := range q.Callers {
		callers[i] = &scopev1.Caller{
			File:     c.File,
			Line:     c.Line,
			Function: c.Function,
		}
	}

	return &scopev1.QueryEvent{
		Id:           q.ID,
		Op:           int32(q.Op),
		Query:        q.Query,
		Args:         q.Args,
		StartTime:    timestamppb.New(q.StartTime),
		Duration:     durationpb.New(q.Duration),
		RowsAffected: q.RowsAffected,
		Error:        q.Error,
		Callers:      callers,
		TxId:         q.TxID,
	}
}
