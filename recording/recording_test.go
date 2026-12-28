package recording

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/telemetryv1"
)

func frame(seq uint64) *sctel.Frame {
	return &sctel.Frame{
		Header: &telemetryv1.FrameHeader{Sequence: seq},
		Actor: &telemetryv1.ActorFrame{State: &telemetryv1.ActorState{
			SeatName: "Pilot", PlayerName: "SECRET_HANDLE", UecBalance: 1234567,
			TrackedContract: &telemetryv1.ActorContract{Details: &telemetryv1.ContractDetails{Title: "SECRET_CONTRACT"}},
			Location:        &telemetryv1.ActorLocation{Hierarchy: []*telemetryv1.LocationName{{Id: "Stanton4", DisplayName: "microTech"}}},
		}},
	}
}

func record(t *testing.T, frames ...*sctel.Frame) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := NewWriter(&buf)
	start := time.Now()
	for i, f := range frames {
		if err := w.Write(f, start.Add(time.Duration(i)*50*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRoundTrip(t *testing.T) {
	original := frame(1)
	// An empty frame is zero bytes long, which must not read as the end.
	b := record(t, original, &sctel.Frame{}, frame(3))
	if !proto.Equal(original, frame(1)) {
		t.Error("Write changed the caller's frame")
	}
	r, err := NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	for i, seq := range []uint64{1, 0, 3} {
		f, at, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if f.GetHeader().GetSequence() != seq || at != time.Duration(i)*50*time.Millisecond {
			t.Errorf("record %d: sequence %d at %s", i, f.GetHeader().GetSequence(), at)
		}
		s := f.GetActor().GetState()
		if s.GetPlayerName() != "" || s.GetUecBalance() != 0 || s.GetTrackedContract() != nil {
			t.Errorf("record %d identifies the player: %v", i, s)
		}
		if i != 1 && (s.GetSeatName() != "Pilot" || len(s.GetLocation().GetHierarchy()) != 1) {
			t.Errorf("record %d lost data: %v", i, s)
		}
	}
	if _, _, err := r.Next(); err != io.EOF {
		t.Errorf("at the end: %v, want io.EOF", err)
	}
}

func TestCutShort(t *testing.T) {
	b := record(t, frame(1), frame(2))
	r, err := NewReader(bytes.NewReader(b[:len(b)-12]))
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, _, err = r.Next()
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("got %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestNotARecording(t *testing.T) {
	if _, err := NewReader(bytes.NewReader([]byte("not gzip at all"))); err == nil {
		t.Error("accepted a text file")
	}
}
