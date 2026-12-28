// Package recording saves telemetry frames to a file and reads them back, so
// that a flight can be replayed in a test or on a desk without the game.
//
// A recording is a gzip stream of records. Each record is the time since the
// first frame, in milliseconds, as a varint, followed by the frame as a
// length-prefixed protobuf message.
//
// A Writer leaves out what identifies the player: the handle, the credit
// balance and the tracked contract. It still holds everywhere they went, so
// it belongs to the player and should not be shared without asking them.
package recording

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/proto"

	"github.com/warricksothr/sctel"
)

// Writer writes a recording.
type Writer struct {
	gz      *gzip.Writer
	started bool
	start   time.Time
}

// NewWriter returns a Writer on w. Close it to finish the recording. Closing
// it does not close w.
func NewWriter(w io.Writer) *Writer { return &Writer{gz: gzip.NewWriter(w)} }

// Write adds a frame that arrived at the given time. It does not change f.
func (w *Writer) Write(f *sctel.Frame, at time.Time) error {
	if !w.started {
		w.started, w.start = true, at
	}
	offset := max(at.Sub(w.start), 0)
	if _, err := w.gz.Write(binary.AppendUvarint(nil, uint64(offset.Milliseconds()))); err != nil {
		return fmt.Errorf("recording: %w", err)
	}
	if _, err := protodelim.MarshalTo(w.gz, redact(f)); err != nil {
		return fmt.Errorf("recording: %w", err)
	}
	return nil
}

// Close writes what is left.
func (w *Writer) Close() error {
	if err := w.gz.Close(); err != nil {
		return fmt.Errorf("recording: %w", err)
	}
	return nil
}

func redact(f *sctel.Frame) *sctel.Frame {
	if f.GetActor().GetState() == nil {
		return f
	}
	f = proto.CloneOf(f)
	s := f.GetActor().GetState()
	s.PlayerName, s.UecBalance, s.TrackedContract = "", 0, nil
	return f
}

// Reader reads a recording.
type Reader struct {
	r *bufio.Reader
}

// NewReader returns a Reader on r. It fails if r does not begin with a gzip
// header.
func NewReader(r io.Reader) (*Reader, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("recording: %w", err)
	}
	return &Reader{r: bufio.NewReader(gz)}, nil
}

// Next returns the next frame and how long after the first one it arrived. At
// the end it returns io.EOF. A recording cut short, as when the program that
// wrote it was killed, ends with an error wrapping io.ErrUnexpectedEOF.
func (r *Reader) Next() (*sctel.Frame, time.Duration, error) {
	ms, err := binary.ReadUvarint(r.r)
	if err == io.EOF {
		return nil, 0, io.EOF
	}
	if err != nil {
		return nil, 0, fmt.Errorf("recording: %w", err)
	}
	f := new(sctel.Frame)
	if err := protodelim.UnmarshalFrom(r.r, f); err != nil {
		// The offset was there, so its frame should have been.
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, 0, fmt.Errorf("recording: %w", err)
	}
	return f, time.Duration(ms) * time.Millisecond, nil
}
