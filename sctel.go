// Package sctel is a client for Star Citizen's Game Telemetry API, the gRPC
// service the game hosts on the player's own computer from Alpha 5.0 on.
//
// The player turns the service on in the game, under Options, Comms, FOIP,
// VR & Head Tracking, by setting Game Telemetry to Yes. The same page shows
// the passphrase every call must send.
//
// # Following the game
//
// Client.Run is the call most programs want. It connects, hands every frame
// to a function, and keeps reconnecting while the game is closed, loading or
// restarting. It returns only when its context ends or when trying again
// cannot help, such as after a wrong passphrase.
//
// A Frame is the message the game sent, unchanged. Most of its parts are
// present only when they apply: there is no actor in the main menu, and no
// vehicle on foot. The generated getters are safe to chain through a missing
// part, so frame.GetVehicle().GetState().GetName() is "" on foot. A zero can
// therefore mean either zero or absent; check the part itself where the
// difference matters.
//
// # Where telemetry may go
//
// The service is not encrypted, so the passphrase and everything the game
// reports can be read by anyone on the path. The Star Citizen Developer Terms
// also require telemetry to stay on the player's device and the peripherals
// connected to it, unless RSI's documentation permits a specific transfer. A
// Client therefore refuses an address that is not loopback unless
// Config.AllowRemote is set.
//
// # Stability
//
// CIG makes no compatibility promise for the API between game releases, and
// the generated types in telemetryv1 follow whatever it does. Everything else
// in this module is written by hand and before v1.0.0 changes only in a minor
// release. README.md has the full promise.
package sctel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/warricksothr/sctel/telemetryv1"
)

// DefaultAddress is where the game serves telemetry.
const DefaultAddress = "127.0.0.1:2942"

const (
	defaultRetryDelay = 3 * time.Second
	defaultStallAfter = 10 * time.Second
)

// Frame is one telemetry frame, as the game sent it. The game sends about 20
// a second.
type Frame = telemetryv1.TelemetryStreamResponse

var (
	// ErrPassphrase reports that the game refused the passphrase. An open
	// stream also ends with it when the player generates a new one. Only the
	// player can fix it.
	ErrPassphrase = errors.New("sctel: the game refused the passphrase")

	// ErrUnsupported reports a game whose service lacks the method called.
	// This module's schema is probably for a different release.
	ErrUnsupported = errors.New("sctel: the game does not support this call")

	// ErrUnavailable reports that nothing answered, or that the game has no
	// passphrase yet. It is the ordinary state while the game is closed.
	ErrUnavailable = errors.New("sctel: the game is not serving telemetry")

	// ErrStalled reports a connected game that stopped building new frames.
	ErrStalled = errors.New("sctel: the game stopped sending new frames")
)

// Config says how to reach the game. Only Passphrase is required.
type Config struct {
	// Passphrase is the Game Telemetry Passphrase from the game's options: 1
	// to 128 printable ASCII characters.
	Passphrase string

	// Address is host:port. Empty means DefaultAddress.
	Address string

	// AllowRemote permits an Address that is not loopback. The package
	// comment says what that exposes.
	AllowRemote bool

	// RetryDelay is how long Run waits before connecting again. Zero means 3
	// seconds.
	RetryDelay time.Duration

	// StallAfter is how long a stream may go without a new frame before it
	// ends with ErrStalled. Zero means 10 seconds.
	StallAfter time.Duration
}

// Client talks to one game. It is safe for concurrent use.
type Client struct {
	cfg  Config
	conn *grpc.ClientConn
	api  telemetryv1.GameTelemetryServiceClient
}

// New checks cfg and returns a client for it. It does not connect, so it
// succeeds while the game is closed. Close the client when done with it.
func New(cfg Config) (*Client, error) {
	if err := checkPassphrase(cfg.Passphrase); err != nil {
		return nil, err
	}
	if cfg.Address == "" {
		cfg.Address = DefaultAddress
	}
	host, _, err := net.SplitHostPort(cfg.Address)
	if err != nil {
		return nil, fmt.Errorf("sctel: address: %w", err)
	}
	if !cfg.AllowRemote && !isLoopback(host) {
		return nil, fmt.Errorf("sctel: %s is not this computer, and the connection is not encrypted; set AllowRemote to use it anyway", host)
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = defaultRetryDelay
	}
	if cfg.StallAfter <= 0 {
		cfg.StallAfter = defaultStallAfter
	}
	conn, err := grpc.NewClient("passthrough:///"+cfg.Address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		// A system proxy has no business seeing a loopback passphrase.
		grpc.WithNoProxy(),
		// gRPC reconnects in the background. By default its delay grows to
		// two minutes while the game is closed, and Run would miss the start
		// of a session.
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: cfg.RetryDelay, Multiplier: 1, MaxDelay: cfg.RetryDelay},
			MinConnectTimeout: 5 * time.Second,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("sctel: %w", err)
	}
	return &Client{cfg: cfg, conn: conn, api: telemetryv1.NewGameTelemetryServiceClient(conn)}, nil
}

// Close releases the connection and ends any open stream.
func (c *Client) Close() error { return c.conn.Close() }

// Stream connects once and calls fn with each new frame, in order, until the
// stream ends. A slow fn delays the frames behind it. Frames the game repeats
// are dropped.
//
// It returns fn's error if fn returns one, ctx's error if ctx ends, and
// otherwise an error wrapping one of this package's where one applies. It
// never returns nil.
func (c *Client) Stream(ctx context.Context, fn func(*Frame) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	watchdog := time.AfterFunc(c.cfg.StallAfter, func() { cancel(ErrStalled) })
	defer watchdog.Stop()

	stream, err := c.api.TelemetryStream(c.authorize(ctx), &telemetryv1.TelemetryStreamRequest{})
	if err != nil {
		return streamError(ctx, err)
	}
	var last uint64
	for first := true; ; {
		frame, err := stream.Recv()
		if err != nil {
			return streamError(ctx, err)
		}
		seq := frame.GetHeader().GetSequence()
		if !first && seq == last {
			continue
		}
		first, last = false, seq
		// The watchdog times the game, not fn.
		watchdog.Stop()
		if err := fn(frame); err != nil {
			return err
		}
		watchdog.Reset(c.cfg.StallAfter)
	}
}

// Handler receives what Run sees. Run calls its functions one at a time.
type Handler struct {
	// Frame is called with every new frame. An error from it ends Run.
	Frame func(*Frame) error

	// Connected, if set, is called before the first frame of each
	// connection. State built from earlier frames may be out of date: the
	// player can have moved, or restarted the game.
	Connected func()

	// Waiting, if set, is called each time a connection ends or fails and
	// Run is about to wait and try again. The error says why.
	Waiting func(error)
}

// Run follows the game until ctx ends, reconnecting as needed. It returns
// ctx's error, an error from h.Frame, or an error that a retry cannot fix:
// one wrapping ErrPassphrase or ErrUnsupported.
func (c *Client) Run(ctx context.Context, h Handler) error {
	for {
		var stop error
		connected := false
		err := c.Stream(ctx, func(f *Frame) error {
			if !connected {
				connected = true
				if h.Connected != nil {
					h.Connected()
				}
			}
			if h.Frame != nil {
				stop = h.Frame(f)
			}
			return stop
		})
		switch {
		case stop != nil:
			return stop
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrPassphrase), errors.Is(err, ErrUnsupported):
			return err
		}
		if h.Waiting != nil {
			h.Waiting(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.cfg.RetryDelay):
		}
	}
}

func (c *Client) authorize(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+c.cfg.Passphrase)
}

// streamError prefers the reason this side ended the stream over the
// cancellation gRPC reports for it.
func streamError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return callError(err)
}

func callError(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return fmt.Errorf("sctel: %w", err)
	}
	var kind error
	switch st.Code() {
	case codes.Unauthenticated, codes.PermissionDenied:
		kind = ErrPassphrase
	case codes.Unimplemented:
		kind = ErrUnsupported
	case codes.Unavailable:
		kind = ErrUnavailable
	default:
		return fmt.Errorf("sctel: %w", err)
	}
	return fmt.Errorf("%w: %s", kind, st.Message())
}

func checkPassphrase(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("sctel: the passphrase is empty")
	}
	if len(s) > 128 {
		return errors.New("sctel: the passphrase is longer than 128 characters")
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e {
			return errors.New("sctel: the passphrase has a character that is not printable ASCII")
		}
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
