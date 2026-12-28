package sctel_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/sctest"
	"github.com/warricksothr/sctel/telemetryv1"
)

const pass = "test-only SECRET"

func frame(seq uint64) *sctel.Frame {
	return &sctel.Frame{Header: &telemetryv1.FrameHeader{Sequence: seq}}
}

func start(t *testing.T, g *sctest.Game, change func(*sctel.Config)) *sctel.Client {
	t.Helper()
	g.Passphrase = pass
	addr, err := g.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	cfg := sctel.Config{Passphrase: pass, Address: addr, RetryDelay: 20 * time.Millisecond}
	if change != nil {
		change(&cfg)
	}
	c, err := sctel.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func timeout(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestNewChecksItsConfig(t *testing.T) {
	for name, cfg := range map[string]sctel.Config{
		"no passphrase":    {},
		"blank passphrase": {Passphrase: "  "},
		"long passphrase":  {Passphrase: strings.Repeat("x", 129)},
		"not ASCII":        {Passphrase: "pässword"},
		"line break":       {Passphrase: "a\nb"},
		"no port":          {Passphrase: pass, Address: "127.0.0.1"},
		"remote":           {Passphrase: pass, Address: "192.168.1.20:2942"},
		"any interface":    {Passphrase: pass, Address: "0.0.0.0:2942"},
	} {
		if c, err := sctel.New(cfg); err == nil {
			c.Close()
			t.Errorf("%s: accepted", name)
		} else if cfg.Passphrase != "" && strings.TrimSpace(cfg.Passphrase) != "" && strings.Contains(err.Error(), cfg.Passphrase) {
			t.Errorf("%s: the error quotes the passphrase: %v", name, err)
		}
	}
	for _, addr := range []string{"", "localhost:2942", "[::1]:2942", "127.0.0.2:1"} {
		c, err := sctel.New(sctel.Config{Passphrase: pass, Address: addr})
		if err != nil {
			t.Errorf("%q: %v", addr, err)
			continue
		}
		c.Close()
	}
	c, err := sctel.New(sctel.Config{Passphrase: pass, Address: "192.168.1.20:2942", AllowRemote: true})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestStreamDropsRepeatedFrames(t *testing.T) {
	c := start(t, &sctest.Game{Stream: func(_ context.Context, send func(*sctel.Frame) error) error {
		for _, seq := range []uint64{0, 0, 1, 1, 2} {
			if err := send(frame(seq)); err != nil {
				return err
			}
		}
		return nil
	}}, nil)
	var got []uint64
	err := c.Stream(timeout(t), func(f *sctel.Frame) error {
		got = append(got, f.GetHeader().GetSequence())
		return nil
	})
	if err == nil {
		t.Error("a stream that ended returned nil")
	}
	if len(got) != 3 || got[0] != 0 || got[1] != 1 || got[2] != 2 {
		t.Errorf("got frames %v, want 0, 1, 2", got)
	}
}

// A game that keeps sending the same frame has frozen, even though the
// connection is busy.
func TestStreamEndsWhenTheGameFreezes(t *testing.T) {
	c := start(t, &sctest.Game{Stream: func(ctx context.Context, send func(*sctel.Frame) error) error {
		for ctx.Err() == nil {
			if err := send(frame(7)); err != nil {
				return err
			}
			time.Sleep(5 * time.Millisecond)
		}
		return nil
	}}, func(cfg *sctel.Config) { cfg.StallAfter = 100 * time.Millisecond })
	if err := c.Stream(timeout(t), func(*sctel.Frame) error { return nil }); !errors.Is(err, sctel.ErrStalled) {
		t.Fatalf("got %v, want ErrStalled", err)
	}
}

func TestSlowHandlerIsNotAStall(t *testing.T) {
	c := start(t, &sctest.Game{Stream: func(_ context.Context, send func(*sctel.Frame) error) error {
		return errors.Join(send(frame(1)), send(frame(2)))
	}}, func(cfg *sctel.Config) { cfg.StallAfter = 100 * time.Millisecond })
	n := 0
	err := c.Stream(timeout(t), func(*sctel.Frame) error {
		n++
		time.Sleep(250 * time.Millisecond)
		return nil
	})
	if n != 2 || errors.Is(err, sctel.ErrStalled) {
		t.Fatalf("handled %d frames, then %v", n, err)
	}
}

func TestRunReconnects(t *testing.T) {
	c := start(t, &sctest.Game{Stream: func(_ context.Context, send func(*sctel.Frame) error) error {
		return send(frame(1)) // then the game closes the stream
	}}, nil)
	ctx, cancel := context.WithCancel(timeout(t))
	connected, waited := 0, 0
	err := c.Run(ctx, sctel.Handler{
		Connected: func() {
			if connected++; connected == 3 {
				cancel()
			}
		},
		Waiting: func(error) { waited++ },
	})
	if !errors.Is(err, context.Canceled) || connected != 3 || waited != 2 {
		t.Fatalf("connected %d times, waited %d, then %v", connected, waited, err)
	}
}

// The usual order of events: the program is running before the game is.
func TestRunWaitsForTheGameToStart(t *testing.T) {
	first := &sctest.Game{Passphrase: pass}
	addr, err := first.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	c, err := sctel.New(sctel.Config{Passphrase: pass, Address: addr, RetryDelay: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	game := &sctest.Game{Passphrase: pass, Stream: func(ctx context.Context, send func(*sctel.Frame) error) error {
		return send(frame(1))
	}}
	started, done := false, errors.New("done")
	err = c.Run(timeout(t), sctel.Handler{
		Waiting: func(err error) {
			if started {
				return
			}
			if !errors.Is(err, sctel.ErrUnavailable) {
				t.Errorf("waiting for %v, want ErrUnavailable", err)
			}
			if _, err := game.Start(addr); err != nil {
				t.Fatal(err)
			}
			started = true
		},
		Frame: func(*sctel.Frame) error { return done },
	})
	if started {
		defer game.Close()
	}
	if err != done {
		t.Fatalf("got %v, want the handler's own error", err)
	}
}

func TestRunStopsOnAWrongPassphrase(t *testing.T) {
	c := start(t, &sctest.Game{}, func(cfg *sctel.Config) { cfg.Passphrase = "a wrong SECRET" })
	err := c.Run(timeout(t), sctel.Handler{Waiting: func(err error) { t.Errorf("retried after %v", err) }})
	if !errors.Is(err, sctel.ErrPassphrase) {
		t.Fatalf("got %v, want ErrPassphrase", err)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("the error quotes the passphrase: %v", err)
	}
}

func TestActions(t *testing.T) {
	var held uint32
	c := start(t, &sctest.Game{
		Actions: []*telemetryv1.TriggerableAction{{ActionName: "v_invoke_ping", Category: "Scanning", Holdable: true}},
		Trigger: func(r *telemetryv1.TriggerGameActionRequest) *telemetryv1.TriggerGameActionResponse {
			held = r.GetHoldMs()
			s := telemetryv1.TriggerGameActionStatus_TRIGGER_GAME_ACTION_STATUS_OK
			if r.GetActionName() != "v_invoke_ping" {
				s = telemetryv1.TriggerGameActionStatus_TRIGGER_GAME_ACTION_STATUS_UNKNOWN_ACTION
			}
			return &telemetryv1.TriggerGameActionResponse{Status: s}
		},
	}, nil)
	ctx := timeout(t)
	list, err := c.Actions(ctx)
	if err != nil || len(list) != 1 || list[0] != (sctel.Action{Name: "v_invoke_ping", Category: "Scanning", Holdable: true}) {
		t.Fatalf("Actions = %v, %v", list, err)
	}
	if err := c.Hold(ctx, "v_invoke_ping", 1500*time.Millisecond); err != nil || held != 1500 {
		t.Fatalf("Hold: %v, held for %d ms", err, held)
	}
	if err := c.Hold(ctx, "v_invoke_ping", time.Minute); err == nil {
		t.Fatal("held for a minute")
	}
	var refused *sctel.ActionError
	if err := c.Trigger(ctx, "v_nonsense"); !errors.As(err, &refused) || refused.Action != "v_nonsense" {
		t.Fatalf("Trigger of an unknown action: %v", err)
	}
}
