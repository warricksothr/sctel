// Package sctest is a stand-in for the game's telemetry service, for testing
// programs that use sctel without running Star Citizen.
package sctest

import (
	"context"
	"net"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/telemetryv1"
)

// Game answers as the game would. Set its fields before calling Start.
type Game struct {
	// Passphrase is the one the game accepts.
	Passphrase string

	// Stream serves one connection. It sends frames with send until ctx ends
	// or send fails. Returning ends the stream: nil as the game closing it,
	// or a gRPC status error.
	Stream func(ctx context.Context, send func(*sctel.Frame) error) error

	// Actions is what the game says can be triggered.
	Actions []*telemetryv1.TriggerableAction

	// Trigger decides the outcome of an action. Nil means every action works.
	Trigger func(*telemetryv1.TriggerGameActionRequest) *telemetryv1.TriggerGameActionResponse

	telemetryv1.UnimplementedGameTelemetryServiceServer
	server *grpc.Server
	served sync.WaitGroup
}

// Start serves on addr, such as "127.0.0.1:0" for any free port, and returns
// the address in use. Close stops it.
func (g *Game) Start(addr string) (string, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	g.server = grpc.NewServer()
	telemetryv1.RegisterGameTelemetryServiceServer(g.server, g)
	g.served.Go(func() { _ = g.server.Serve(l) })
	return l.Addr().String(), nil
}

// Close ends every stream and stops serving, as the game exiting would.
func (g *Game) Close() {
	g.server.Stop()
	g.served.Wait()
}

func (g *Game) check(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+g.Passphrase {
		return status.Error(codes.Unauthenticated, "wrong passphrase")
	}
	return nil
}

// TelemetryStream implements the service.
func (g *Game) TelemetryStream(_ *telemetryv1.TelemetryStreamRequest, s grpc.ServerStreamingServer[telemetryv1.TelemetryStreamResponse]) error {
	if err := g.check(s.Context()); err != nil {
		return err
	}
	if g.Stream == nil {
		<-s.Context().Done()
		return nil
	}
	return g.Stream(s.Context(), s.Send)
}

// ListTriggerableActions implements the service.
func (g *Game) ListTriggerableActions(ctx context.Context, _ *telemetryv1.ListTriggerableActionsRequest) (*telemetryv1.ListTriggerableActionsResponse, error) {
	if err := g.check(ctx); err != nil {
		return nil, err
	}
	return &telemetryv1.ListTriggerableActionsResponse{Actions: g.Actions}, nil
}

// TriggerGameAction implements the service.
func (g *Game) TriggerGameAction(ctx context.Context, req *telemetryv1.TriggerGameActionRequest) (*telemetryv1.TriggerGameActionResponse, error) {
	if err := g.check(ctx); err != nil {
		return nil, err
	}
	if g.Trigger != nil {
		return g.Trigger(req), nil
	}
	return &telemetryv1.TriggerGameActionResponse{Status: telemetryv1.TriggerGameActionStatus_TRIGGER_GAME_ACTION_STATUS_OK}, nil
}
