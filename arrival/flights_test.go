package arrival

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/recording"
	"github.com/warricksothr/sctel/telemetryv1"
)

var update = flag.Bool("update", false, "rewrite the .want file beside each flight recording")

// TestFlights plays each recording in testdata/flights, and in its private
// folder, which git ignores, through a Detector. What it announces must match
// the .want file beside the recording. testdata/flights/README.md says how to
// add one.
func TestFlights(t *testing.T) {
	var files []string
	for _, dir := range []string{"testdata/flights", "testdata/flights/private"} {
		found, err := filepath.Glob(filepath.Join(dir, "*.sctel"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, found...)
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".sctel"), func(t *testing.T) {
			got, err := announcements(file)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.TrimSuffix(file, ".sctel") + ".want"
			if *update {
				if err := os.WriteFile(want, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			b, err := os.ReadFile(want)
			if err != nil {
				t.Fatalf("%v; run go test ./arrival -run TestFlights -update to write it, then check it", err)
			}
			if string(b) != got {
				t.Errorf("announced\n%s\nwant\n%s", got, b)
			}
		})
	}
}

// announcements plays a recording through a new Detector and lists what it
// announces, one line each, timed from the start of the recording.
func announcements(file string) (string, error) {
	in, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer in.Close()
	r, err := recording.NewReader(in)
	if err != nil {
		return "", err
	}
	d := New()
	start := time.Unix(1_800_000_000, 0)
	var b strings.Builder
	for {
		f, at, err := r.Next()
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			return b.String(), nil
		}
		if err != nil {
			return "", err
		}
		if path, ok := d.Next(f, start.Add(at)); ok {
			names := []string{path.Here().Name}
			for _, p := range path.Around() {
				names = append(names, p.Name)
			}
			fmt.Fprintf(&b, "%02d:%06.3f  %s\n", int(at.Minutes()), (at % time.Minute).Seconds(), strings.Join(names, ", "))
		}
	}
}

// The harness itself, on a flight made up here.
func TestAnnouncements(t *testing.T) {
	file := filepath.Join(t.TempDir(), "flight.sctel")
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	w := recording.NewWriter(out)
	start := time.Unix(1_800_000_000, 0)
	name := func(f *sctel.Frame) {
		for _, l := range f.Actor.State.Location.Hierarchy {
			l.DisplayName = map[string]string{"StantonSolarSystem": "Stanton System", "Stanton4": "microTech"}[l.Id]
		}
	}
	for ms := 0; ms < 2000; ms += 50 {
		ids := []string{"StantonSolarSystem"}
		if ms >= 1000 {
			ids = append(ids, "Stanton4")
		}
		f := at(ids, name)
		f.Header = &telemetryv1.FrameHeader{Sequence: uint64(ms)}
		if err := w.Write(f, start.Add(time.Duration(ms)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), out.Close()); err != nil {
		t.Fatal(err)
	}
	got, err := announcements(file)
	if want := "00:01.500  microTech, Stanton System\n"; err != nil || got != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
}
