// Package cli is the sctel command.
package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/arrival"
	"github.com/warricksothr/sctel/recording"
	"github.com/warricksothr/sctel/sctest"
)

const passphraseVar = "SCTEL_PASSPHRASE"

const usage = `sctel shows, records and replays Star Citizen telemetry.

  sctel places [-raw] [-in FILE]   print each place as you arrive, or as a
                                   recording did; -raw says why
  sctel watch [-every 1s]          print frames as JSON, one per line
  sctel record FILE                save frames to a new file until Ctrl+C
  sctel replay [-speed 1] FILE     play a recording as if it were the game
  sctel trim [-from D] [-to D] IN OUT
                                   save part of a recording, such as -from
                                   13m20s -to 13m50s, to a new file

In the game, open Options > Comms, FOIP, VR & Head Tracking, set Game
Telemetry to Yes, and click Game Telemetry Passphrase to copy it. sctel asks
for it, or takes it from ` + passphraseVar + `.

Every command takes -addr, the address of the game or of the replay. Telemetry
stays on this computer: nothing is sent anywhere, and only record writes a
file. A recording leaves out your handle, balance and contract, but it holds
everywhere you went.
`

// Env is what the command uses of its process.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
}

// Run runs one command until it finishes or ctx ends.
func Run(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, usage)
		return errors.New("no command")
	}
	commands := map[string]func(context.Context, []string, Env) error{
		"places": places, "watch": watch, "record": record, "replay": replay, "trim": trim,
	}
	switch name := args[0]; name {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(env.Stdout, usage)
		return nil
	default:
		cmd, ok := commands[name]
		if !ok {
			return fmt.Errorf("unknown command %q; run sctel help", name)
		}
		err := cmd(ctx, args[1:], env)
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
}

func newFlags(name string, env Env) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("sctel "+name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	return fs, fs.String("addr", sctel.DefaultAddress, "`address` of the game or replay")
}

func parse(fs *flag.FlagSet, args []string, files int) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != files {
		return fmt.Errorf("%s takes %d file argument(s), got %d; flags go first", fs.Name(), files, fs.NArg())
	}
	return nil
}

func places(ctx context.Context, args []string, env Env) error {
	fs, addr := newFlags("places", env)
	raw := fs.Bool("raw", false, "also print each change in the location and in quantum travel, and why each was or was not an arrival")
	in := fs.String("in", "", "read a recording `file` instead of following the game")
	if err := parse(fs, args, 0); err != nil {
		return err
	}
	p := &printer{out: env.Stdout, raw: *raw, d: arrival.New()}
	p.d.Trace = func(why string) { p.line("why", why) }
	if *in == "" {
		p.clock = func(now time.Time) string { return now.Format(time.TimeOnly) }
		return follow(ctx, *addr, env, p.reset, func(f *sctel.Frame) error { return p.frame(f, time.Now()) })
	}
	// A recording is timed from its start, which is where the times printed
	// count from too.
	var start time.Time
	p.clock = func(now time.Time) string { return offset(now.Sub(start)) }
	p.reset()
	return play(ctx, *in, 0, func(f *sctel.Frame, at time.Duration) error { return p.frame(f, start.Add(at)) })
}

// offset is a time into a recording, such as 13:33.250.
func offset(d time.Duration) string {
	return fmt.Sprintf("%02d:%06.3f", int(d.Minutes()), (d % time.Minute).Seconds())
}

// printer prints what places sees.
type printer struct {
	out   io.Writer
	raw   bool
	d     *arrival.Detector
	clock func(time.Time) string
	now   time.Time
	err   error

	location, quantum string // as last printed
}

func (p *printer) reset() {
	p.d.Reset()
	p.location, p.quantum = "", ""
}

func (p *printer) frame(f *sctel.Frame, now time.Time) error {
	p.now = now
	if p.raw {
		if at := describe(arrival.PathOf(f)); at != p.location {
			p.location = at
			p.line("at", at+flying(f))
		}
		if q, more := travel(f); q != "" && q != p.quantum {
			p.quantum = q
			p.line("quantum", q+more)
		}
	}
	if path, ok := p.d.Next(f, now); ok {
		names := []string{path.Here().Name}
		for _, place := range path.Around() {
			names = append(names, place.Name)
		}
		p.line("arrived", strings.Join(names, ", ")+flying(f))
	}
	return p.err
}

// line prints one line: in raw output under a label, and otherwise only
// arrivals.
func (p *printer) line(label, text string) {
	if p.err != nil {
		return
	}
	switch {
	case p.raw:
		_, p.err = fmt.Fprintf(p.out, "%s  %-8s %s\n", p.clock(p.now), label, text)
	case label == "arrived":
		_, p.err = fmt.Fprintf(p.out, "%s  %s\n", p.clock(p.now), text)
	}
}

// describe is a location by name and by ID.
func describe(path arrival.Path) string {
	if len(path) == 0 {
		return "(unknown)"
	}
	var names, ids []string
	for _, p := range path {
		names = append(names, p.Name)
		ids = append(ids, p.ID)
	}
	return strings.Join(names, " > ") + "  (" + strings.Join(ids, " > ") + ")"
}

// travel describes quantum travel by its state and destination, which change
// seldom, and then by the time left, which changes every frame.
func travel(f *sctel.Frame) (string, string) {
	q := f.GetVehicle().GetState().GetQuantumTravel()
	if q == nil {
		return "", ""
	}
	s := strings.ToLower(strings.TrimPrefix(q.GetState().String(), "QUANTUM_TRAVEL_STATE_"))
	if to := q.GetDestination(); to != nil {
		s += fmt.Sprintf(" to %s (%s)", to.GetDisplayName(), to.GetId())
	}
	if q.EtaSeconds == nil {
		return s, ""
	}
	return s, fmt.Sprintf(", %.1f s left", q.GetEtaSeconds())
}

// flying describes how the ship was moving, which shows how far out the game
// changes the location.
func flying(f *sctel.Frame) string {
	i := f.GetVehicle().GetState().GetFlight().GetInstruments()
	if i == nil {
		return ""
	}
	s := fmt.Sprintf("  [%.0f m/s", i.GetSpeed())
	// The largest float means there is no reading.
	if i.Altitude != nil && i.GetAltitude() < 1e30 {
		s += fmt.Sprintf(", %.1f km up", i.GetAltitude()/1000)
	}
	return s + "]"
}

func watch(ctx context.Context, args []string, env Env) error {
	fs, addr := newFlags("watch", env)
	every := fs.Duration("every", time.Second, "print at most one frame per `interval`; 0 prints all")
	if err := parse(fs, args, 0); err != nil {
		return err
	}
	var next time.Time
	return follow(ctx, *addr, env, nil, func(f *sctel.Frame) error {
		now := time.Now()
		if now.Before(next) {
			return nil
		}
		next = now.Add(*every)
		b, err := protojson.Marshal(f)
		if err != nil {
			return err
		}
		// protojson varies its spacing on purpose.
		var line bytes.Buffer
		if err := json.Compact(&line, b); err != nil {
			return err
		}
		line.WriteByte('\n')
		_, err = line.WriteTo(env.Stdout)
		return err
	})
}

func record(ctx context.Context, args []string, env Env) (err error) {
	fs, addr := newFlags("record", env)
	if err := parse(fs, args, 1); err != nil {
		return err
	}
	// O_EXCL: a mistyped name must not cost an earlier flight.
	out, err := os.OpenFile(fs.Arg(0), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := recording.NewWriter(out)
	n := 0
	defer func() {
		err = errors.Join(err, w.Close(), out.Close())
		fmt.Fprintf(env.Stderr, "saved %d frames to %s\n", n, fs.Arg(0))
	}()
	err = follow(ctx, *addr, env, nil, func(f *sctel.Frame) error {
		n++
		return w.Write(f, time.Now())
	})
	if errors.Is(err, context.Canceled) {
		err = nil // Ctrl+C is how a recording ends
	}
	return err
}

func replay(ctx context.Context, args []string, env Env) error {
	fs, addr := newFlags("replay", env)
	speed := fs.Float64("speed", 1, "how many times faster than it was recorded")
	if err := parse(fs, args, 1); err != nil {
		return err
	}
	if !(*speed > 0) {
		return errors.New("-speed must be above 0")
	}
	// Fail now rather than when a program connects.
	if err := play(ctx, fs.Arg(0), 0, func(*sctel.Frame, time.Duration) error { return nil }); err != nil {
		return err
	}
	pass, err := passphrase(env, "Passphrase to accept: ")
	if err != nil {
		return err
	}
	game := &sctest.Game{Passphrase: pass, Stream: func(ctx context.Context, send func(*sctel.Frame) error) error {
		err := play(ctx, fs.Arg(0), *speed, func(f *sctel.Frame, _ time.Duration) error { return send(f) })
		if err != nil {
			return err
		}
		fmt.Fprintln(env.Stderr, "played to the end")
		<-ctx.Done()
		return nil
	}}
	at, err := game.Start(*addr)
	if err != nil {
		return fmt.Errorf("%w (is the game running?)", err)
	}
	defer game.Close()
	fmt.Fprintf(env.Stderr, "replaying on %s to each program that connects; Ctrl+C stops\n", at)
	<-ctx.Done()
	return ctx.Err()
}

// play sends a recording at the given speed, or without waiting at speed 0,
// with the time of each frame into the recording.
func play(ctx context.Context, name string, speed float64, send func(*sctel.Frame, time.Duration) error) error {
	in, err := os.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	r, err := recording.NewReader(in)
	if err != nil {
		return err
	}
	start := time.Now()
	for {
		f, at, err := r.Next()
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil // a recording cut short is still worth playing
		}
		if err != nil {
			return err
		}
		if speed > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Until(start.Add(time.Duration(float64(at) / speed)))):
			}
		}
		if err := send(f, at); err != nil {
			return err
		}
	}
}

func trim(ctx context.Context, args []string, env Env) (err error) {
	fs := flag.NewFlagSet("sctel trim", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	from := fs.Duration("from", 0, "keep frames from this `time` into the recording")
	to := fs.Duration("to", 0, "and before this `time`; 0 is the end")
	if err := parse(fs, args, 2); err != nil {
		return err
	}
	if *to != 0 && *to <= *from {
		return errors.New("-to must come after -from")
	}
	out, err := os.OpenFile(fs.Arg(1), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := recording.NewWriter(out)
	n := 0
	defer func() {
		err = errors.Join(err, w.Close(), out.Close())
		if err != nil {
			os.Remove(fs.Arg(1))
			return
		}
		fmt.Fprintf(env.Stderr, "saved %d frames to %s\n", n, fs.Arg(1))
	}()
	var start time.Time
	err = play(ctx, fs.Arg(0), 0, func(f *sctel.Frame, at time.Duration) error {
		if at < *from || *to != 0 && at >= *to {
			return nil
		}
		n++
		return w.Write(f, start.Add(at))
	})
	if err == nil && n == 0 {
		err = errors.New("no frames in that part of the recording")
	}
	return err
}

// follow connects and hands every frame to fn, saying on Stderr what the
// connection is doing.
func follow(ctx context.Context, addr string, env Env, connected func(), fn func(*sctel.Frame) error) error {
	pass, err := passphrase(env, "Game Telemetry Passphrase: ")
	if err != nil {
		return err
	}
	c, err := sctel.New(sctel.Config{Passphrase: pass, Address: addr})
	if err != nil {
		return err
	}
	defer c.Close()
	waiting := false
	return c.Run(ctx, sctel.Handler{
		Frame: fn,
		Connected: func() {
			waiting = false
			fmt.Fprintln(env.Stderr, "connected")
			if connected != nil {
				connected()
			}
		},
		Waiting: func(err error) {
			if !waiting {
				fmt.Fprintf(env.Stderr, "waiting for the game (%v)\n", err)
			}
			waiting = true
		},
	})
}

// passphrase is never a flag, because other programs can read a command line.
func passphrase(env Env, prompt string) (string, error) {
	if p := env.Getenv(passphraseVar); p != "" {
		return p, nil
	}
	if f, ok := env.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(env.Stderr, prompt)
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(env.Stderr)
		return strings.TrimSpace(string(b)), err
	}
	line, err := bufio.NewReader(env.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	if line = strings.TrimSpace(line); line == "" {
		return "", fmt.Errorf("no passphrase: set %s or type it when asked", passphraseVar)
	}
	return line, nil
}
