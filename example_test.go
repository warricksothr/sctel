package sctel_test

import (
	"context"
	"fmt"
	"time"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/arrival"
	"github.com/warricksothr/sctel/sctest"
	"github.com/warricksothr/sctel/telemetryv1"
)

// Print each place as the player arrives. The game here is a stand-in whose
// player flies from space to a city.
func Example() {
	addr, stop := flight()
	defer stop()

	client, err := sctel.New(sctel.Config{
		Passphrase: "from the game's options",
		Address:    addr, // leave out for the real game
	})
	if err != nil {
		panic(err)
	}
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	arrivals := arrival.New()
	err = client.Run(ctx, sctel.Handler{
		Connected: arrivals.Reset,
		Frame: func(f *sctel.Frame) error {
			if path, ok := arrivals.Next(f, time.Now()); ok {
				fmt.Println(path.Here().Name)
				for _, p := range path.Around() {
					fmt.Println("  in", p.Name)
				}
				cancel()
			}
			return nil
		},
	})
	fmt.Println(err)
	// Output:
	// New Babbage
	//   in microTech
	//   in Stanton System
	// context canceled
}

func flight() (addr string, stop func()) {
	game := &sctest.Game{
		Passphrase: "from the game's options",
		Stream: func(ctx context.Context, send func(*sctel.Frame) error) error {
			path := []*telemetryv1.LocationName{
				{Id: "StantonSolarSystem", DisplayName: "Stanton System"},
				{Id: "Stanton4", DisplayName: "microTech"},
				{Id: "Stanton4_NewBabbage", DisplayName: "New Babbage"},
			}
			for seq := uint64(1); ctx.Err() == nil; seq++ {
				here := path
				if seq < 3 {
					here = path[:1]
				}
				if err := send(&sctel.Frame{
					Header: &telemetryv1.FrameHeader{Sequence: seq},
					Game:   &telemetryv1.GameFrame{State: telemetryv1.GameState_GAME_STATE_IN_GAME},
					Actor:  &telemetryv1.ActorFrame{State: &telemetryv1.ActorState{Location: &telemetryv1.ActorLocation{Hierarchy: here}}},
				}); err != nil {
					return err
				}
				time.Sleep(50 * time.Millisecond)
			}
			return nil
		},
	}
	addr, err := game.Start("127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	return addr, game.Close
}
