# sctel

sctel is a Go module for Star Citizen's Game Telemetry API, the gRPC
service the game has hosted on the player's own computer since Alpha 5.0.
It follows the game through restarts, works out when the player has arrived
somewhere, and records flights so a program can be tested without the game.

```go
client, err := sctel.New(sctel.Config{Passphrase: passphrase})
if err != nil {
	return err
}
defer client.Close()

arrivals := arrival.New()
err = client.Run(ctx, sctel.Handler{
	Connected: arrivals.Reset,
	Frame: func(f *sctel.Frame) error {
		if path, ok := arrivals.Next(f, time.Now()); ok {
			fmt.Println("Welcome to", path.Here().Name)
		}
		return nil
	},
})
```

This is an independent community project. Neither RSI nor Cloud Imperium
Games endorses or supports it.

## Turning telemetry on

In the game, open Options > Comms, FOIP, VR & Head Tracking. Set Local
Services Access to Local Only and Game Telemetry to Yes. Click Game
Telemetry Passphrase to copy it.

## Packages

| Package | Purpose |
|---|---|
| `sctel` | The client. `Run` follows the game and reconnects; `Stream` is one connection; `Actions`, `Trigger` and `Hold` are the game's actions. |
| `sctel/arrival` | Turns a flickering location into one arrival per place, through quantum travel and jump tunnels. It can announce a destination as quantum travel ends, before the game puts the player there, and then treats what the location reaches on the way in as part of that arrival. `Detector.Trace` says why it did what it did. |
| `sctel/recording` | Saves frames to a file and reads them back. |
| `sctel/sctest` | A stand-in for the game, for tests. |
| `sctel/telemetryv1` | The message types, generated from CIG's schema for 5.0. |

## The command

```sh
go install github.com/warricksothr/sctel/cmd/sctel@latest
```

| Command | Purpose |
|---|---|
| `sctel places [-raw] [-in FILE]` | Print each place on arrival, with speed and altitude. `-raw` adds every change in the location and in quantum travel, and why each was or was not an arrival. `-in` reads a recording instead of the game, timed from its start. |
| `sctel watch [-every 1s]` | Print frames as JSON, one per line. |
| `sctel record FILE` | Save frames to a new file until Ctrl+C. |
| `sctel replay [-speed 1] FILE` | Play a recording at the game's address, to any program that connects. |
| `sctel trim [-from D] [-to D] IN OUT` | Save part of a recording, such as `-from 13m0s -to 13m50s`, to a new file. |

It asks for the passphrase, or takes it from `SCTEL_PASSPHRASE`.

## Rules for what you build

These come from the [Star Citizen Developer Terms](proto/LICENSE), which
apply to every program that connects to the game. Read them; this is a
summary of the parts that shape a design.

- **Telemetry stays on the player's device** and the peripherals connected to
  it, unless RSI's documentation permits a specific transfer and the player
  turns it on. Sending a location to a chat server or a message bus on
  another machine is such a transfer.
- **Telemetry never triggers an action.** `Trigger` and `Hold` are for
  something the player just did, such as pressing a button.
- **It stays free.** No fees, ads or paid features without RSI's written
  agreement.
- **It says it is unofficial,** under a name of its own.

A recording leaves out the player's handle, credit balance and contract. It
still holds everywhere they went.

## Stability

- **The game decides what `telemetryv1` looks like.** CIG makes no
  compatibility promise between releases. A release of this module follows
  one game schema, and a schema change waits for a minor release.
- **The rest changes only in a minor release** before v1.0.0, with a
  migration note.

Every build is cgo-free (`CGO_ENABLED=0`).

## Development

```sh
just ci        # vet, gofmt, the dependency check, tests, cross-builds
just generate  # rebuild telemetryv1 after replacing the files in proto/
```

Real flights are tests too: each recording in `arrival/testdata/flights`
must announce what the `.want` file beside it says. That folder's
[README](arrival/testdata/flights/README.md) says how to add one, and how to
keep one private.

## License

The hand-written code is MIT. See [LICENSE](LICENSE). The arrival rules are a
port of those in
[Star Big Title](https://github.com/GrakePch/star-big-title) by GrakePCH.

The files in `proto/` come unmodified from
[CIG's SDK](https://github.com/cig-oss/starcitizen-sdk), and `telemetryv1/`
is generated from them. Both are under the
[Star Citizen Developer Terms and Licence](proto/LICENSE), which permits free,
non-commercial Star Citizen projects only.
