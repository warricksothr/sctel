package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/sctest"
	"github.com/warricksothr/sctel/telemetryv1"
)

const pass = "test-only SECRET"

// output is a buffer a command can write while the test reads it.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(b)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func (o *output) wait(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(o.String(), want) {
			return
		}
	}
	t.Fatalf("never printed %q; got:\n%s", want, o)
}

type command struct {
	out, err output
	cancel   context.CancelFunc
	done     chan error
}

func begin(t *testing.T, args ...string) *command {
	ctx, cancel := context.WithCancel(t.Context())
	c := &command{cancel: cancel, done: make(chan error, 1)}
	go func() {
		c.done <- Run(ctx, args, Env{Stdin: strings.NewReader(pass + "\n"), Stdout: &c.out, Stderr: &c.err, Getenv: func(string) string { return "" }})
	}()
	return c
}

func (c *command) stop() error {
	c.cancel()
	return <-c.done
}

// flight is a player who leaves space for microTech, then New Babbage.
func flight(ctx context.Context, send func(*sctel.Frame) error) error {
	path := []*telemetryv1.LocationName{
		{Id: "StantonSolarSystem", DisplayName: "Stanton System"},
		{Id: "Stanton4", DisplayName: "microTech"},
		{Id: "Stanton4_NewBabbage", DisplayName: "New Babbage"},
	}
	altitude := float32(21500)
	for seq := uint64(1); ctx.Err() == nil; seq++ {
		if err := send(&sctel.Frame{
			Header: &telemetryv1.FrameHeader{Sequence: seq},
			Game:   &telemetryv1.GameFrame{State: telemetryv1.GameState_GAME_STATE_IN_GAME},
			Actor: &telemetryv1.ActorFrame{State: &telemetryv1.ActorState{
				PlayerName: "SECRET_HANDLE",
				Location:   &telemetryv1.ActorLocation{Hierarchy: path[:min(1+seq/12, 3)]},
			}},
			Vehicle: &telemetryv1.VehicleFrame{State: &telemetryv1.VehicleState{Flight: &telemetryv1.VehicleFlight{
				Instruments: &telemetryv1.VehicleFlightInstruments{Speed: 310, Altitude: &altitude},
			}}},
		}); err != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// Record a flight, then play the recording to another command.
func TestRecordAndReplay(t *testing.T) {
	game := &sctest.Game{Passphrase: pass, Stream: flight}
	addr, err := game.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	live := begin(t, "places", "-raw", "-addr", addr)
	file := filepath.Join(t.TempDir(), "flight.sctel")
	rec := begin(t, "record", "-addr", addr, file)
	live.out.wait(t, "New Babbage, microTech, Stanton System  [310 m/s, 21.5 km up]\n")
	live.out.wait(t, "at       Stanton System > microTech  (StantonSolarSystem > Stanton4)  [")
	live.out.wait(t, "why      settling on New Babbage\n")
	rec.err.wait(t, "connected")
	time.Sleep(300 * time.Millisecond)
	if err := rec.stop(); err != nil {
		t.Fatalf("record: %v", err)
	}
	if err := live.stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("places: %v", err)
	}
	game.Close()

	again := begin(t, "record", "-addr", addr, file)
	if err := <-again.done; err == nil {
		t.Fatal("record overwrote a file")
	}

	play := begin(t, "replay", "-addr", addr, file)
	play.err.wait(t, "replaying on "+addr)
	replayed := begin(t, "places", "-addr", addr)
	replayed.out.wait(t, "New Babbage, microTech, Stanton System")
	frames := begin(t, "watch", "-every", "0", "-addr", addr)
	frames.out.wait(t, "\n")
	line, _, _ := strings.Cut(frames.out.String(), "\n")
	if !json.Valid([]byte(line)) {
		t.Errorf("watch printed %q, not JSON", line)
	}
	if strings.Contains(frames.out.String(), "SECRET") {
		t.Error("the recording kept the player's handle")
	}
	frames.stop()
	replayed.stop()
	play.stop()

	// The recording read directly, timed from its start, and a part of it.
	read := begin(t, "places", "-raw", "-in", file)
	if err := <-read.done; err != nil {
		t.Fatalf("places -in: %v", err)
	}
	if out := read.out.String(); !strings.HasPrefix(out, "00:00.000  at       Stanton System  (StantonSolarSystem)") ||
		!strings.Contains(out, "arrived  New Babbage, microTech, Stanton System") {
		t.Errorf("places -in printed\n%s", out)
	}
	part := filepath.Join(t.TempDir(), "part.sctel")
	cut := begin(t, "trim", "-from", "200ms", file, part)
	if err := <-cut.done; err != nil {
		t.Fatalf("trim: %v", err)
	}
	again = begin(t, "places", "-raw", "-in", part)
	if err := <-again.done; err != nil {
		t.Fatalf("places -in a trimmed recording: %v", err)
	}
	if out := again.out.String(); !strings.HasPrefix(out, "00:00.000  at") || out == read.out.String() {
		t.Errorf("the trimmed recording printed\n%s", out)
	}
	if empty := begin(t, "trim", "-from", "1h", file, filepath.Join(t.TempDir(), "none.sctel")); <-empty.done == nil {
		t.Error("trimmed to nothing without saying so")
	}
	for _, c := range []*command{live, rec, play, replayed, frames} {
		if strings.Contains(c.out.String()+c.err.String(), pass) {
			t.Error("a command printed the passphrase")
		}
	}
}

func TestMistakes(t *testing.T) {
	for _, args := range [][]string{
		{}, {"plcaes"}, {"record"}, {"record", "a", "b"}, {"places", "extra"},
		{"replay", "no-such-file"}, {"replay", "-speed", "0", "x"}, {"places", "-addr", "10.0.0.5:2942"},
		{"places", "-in", "no-such-file"}, {"trim", "a"}, {"trim", "-from", "2s", "-to", "1s", "a", "b"},
	} {
		if err := <-begin(t, args...).done; err == nil {
			t.Errorf("sctel %q succeeded", args)
		}
	}
	if err := <-begin(t, "help").done; err != nil {
		t.Errorf("help: %v", err)
	}
}
