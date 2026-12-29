# Flight recordings

`TestFlights` plays each `*.sctel` recording here through a `Detector`, and
compares what it announces with the `.want` file beside it. Recordings in
`private/` are played too, but git ignores that folder.

To add one:

1. Record a flight with `sctel record flight.sctel`, or let a program that
   records do it.
2. Find the moment that matters with `sctel places -raw -in flight.sctel`.
3. Cut it out, with half a minute before it so the Detector knows where the
   player was: `sctel trim -from 13m0s -to 13m50s flight.sctel
   arrival/testdata/flights/port-tressler.sctel`.
4. Run `go test ./arrival -run TestFlights -update` to write the `.want` file.
   Read it: it must list what should have been announced, not only what was.
   Fix it by hand where it is wrong, and the test fails until the Detector
   does it right.

A recording leaves out the player's handle, credit balance and contract, but
it holds every place they went and when. Commit one here only if its player
agrees to it being public; otherwise keep it in `private/`.
