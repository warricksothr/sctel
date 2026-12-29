package arrival

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/telemetryv1"
)

const (
	idle      = telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_IDLE
	traveling = telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_TRAVELING
	cooldown  = telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_COOLDOWN
)

var (
	space   = []string{"StantonSolarSystem"}
	planet  = []string{"StantonSolarSystem", "StantonStar", "Stanton1"}
	moon    = []string{"StantonSolarSystem", "StantonStar", "Stanton1", "Stanton1d"}
	city    = []string{"StantonSolarSystem", "StantonStar", "Stanton1", "Lorville"}
	nyxGate = []string{"NyxSolarSystem", "NyxStar", "RR_JP_NyxCastra"}
	gate    = []string{"StantonSolarSystem", "StantonStar", "RR_JP_StantonMagnus"}
)

func at(ids []string, change ...func(*sctel.Frame)) *sctel.Frame {
	loc := &telemetryv1.ActorLocation{}
	for _, id := range ids {
		loc.Hierarchy = append(loc.Hierarchy, &telemetryv1.LocationName{Id: id, DisplayName: id})
	}
	f := &sctel.Frame{
		Game:  &telemetryv1.GameFrame{State: telemetryv1.GameState_GAME_STATE_IN_GAME},
		Actor: &telemetryv1.ActorFrame{State: &telemetryv1.ActorState{Location: loc}},
		Vehicle: &telemetryv1.VehicleFrame{State: &telemetryv1.VehicleState{
			Flight:        &telemetryv1.VehicleFlight{Instruments: &telemetryv1.VehicleFlightInstruments{}},
			QuantumTravel: &telemetryv1.VehicleQuantumTravel{State: idle},
		}},
	}
	for _, c := range change {
		c(f)
	}
	return f
}

func quantumIs(s telemetryv1.QuantumTravelState) func(*sctel.Frame) {
	return func(f *sctel.Frame) { f.Vehicle.State.QuantumTravel.State = s }
}

func speed(v float32) func(*sctel.Frame) {
	return func(f *sctel.Frame) { f.Vehicle.State.Flight.Instruments.Speed = v }
}

func menu(f *sctel.Frame) { f.Game.MenuOpen = true }

func loading(f *sctel.Frame) { f.Game.State = telemetryv1.GameState_GAME_STATE_LOADING }

// step is a frame at a time in milliseconds, and the place it should announce.
type step struct {
	ms    int
	frame *sctel.Frame
	want  string
}

func run(t *testing.T, d *Detector, steps []step) {
	t.Helper()
	start := time.Unix(1_800_000_000, 0)
	for _, s := range steps {
		path, _ := d.Next(s.frame, start.Add(time.Duration(s.ms)*time.Millisecond))
		if got := path.Here().ID; got != s.want {
			t.Fatalf("at %d ms: announced %q, want %q", s.ms, got, s.want)
		}
	}
}

func TestArrivals(t *testing.T) {
	for name, steps := range map[string][]step{
		"a location must hold for half a second": {
			{0, at(space), ""}, {100, at(planet), ""}, {599, at(planet), ""}, {600, at(planet), "Stanton1"}, {650, at(planet), ""},
		},
		"the first location is where the player already was": {
			{0, at(city), ""}, {1000, at(city), ""},
		},
		"moving outward is leaving, not arriving": {
			{0, at(city), ""}, {10, at(planet), ""}, {600, at(planet), ""}, {700, at(space), ""}, {1300, at(space), ""},
		},
		"falling back to the planet does not hide the return to its moon": {
			{0, at(moon), ""}, {10, at(space), ""}, {271, at(planet), ""}, {771, at(planet), ""}, {800, at(moon), ""}, {1300, at(moon), "Stanton1d"},
		},
		"a gap in the location starts the wait again": {
			{0, at(space), ""}, {10, at(planet), ""}, {400, at(nil), ""}, {520, at(planet), ""}, {1019, at(planet), ""}, {1020, at(planet), "Stanton1"},
		},
		"quantum travel holds an arrival until it ends": {
			{0, at(space), ""}, {100, at(planet, quantumIs(traveling)), ""}, {600, at(planet, quantumIs(traveling)), ""},
			{800, at(planet, quantumIs(traveling)), ""}, {900, at(planet, quantumIs(cooldown)), "Stanton1"}, {950, at(planet), ""},
		},
		"a held arrival is dropped when the route changes": {
			{0, at(space), ""}, {10, at(planet, quantumIs(traveling)), ""}, {510, at(planet, quantumIs(traveling)), ""},
			{520, at(moon), ""}, {1020, at(moon), "Stanton1d"},
		},
		"a location reached behind the menu is not announced later": {
			{0, at(space), ""}, {10, at(planet, menu), ""}, {900, at(planet), ""}, {1500, at(planet), ""},
		},
		"loading starts over": {
			{0, at(space), ""}, {10, at(planet, loading), ""}, {600, at(planet), ""}, {1200, at(planet), ""},
		},
		"a jump announces the system once the ship is thrown out": {
			{0, at(nyxGate), ""}, {10, at(gate), ""}, {600, at(gate), ""}, {650, at(gate, speed(1282)), ""},
			{700, at(gate, speed(1200)), "StantonSolarSystem"}, {1300, at(gate), ""},
		},
		"a speed with no reading does not count as thrown out": {
			{0, at(nyxGate), ""}, {10, at(gate), ""}, {600, at(gate, speed(3.4028235e38)), ""}, {650, at(gate, speed(3.4028235e38)), ""},
		},
		"flipping back to the first system cancels the jump": {
			{0, at(nyxGate), ""}, {10, at(gate, speed(1282)), ""}, {60, at(gate, speed(1282)), ""},
			{110, at(nyxGate, speed(1282)), ""}, {700, at(nyxGate, speed(1282)), ""},
		},
		"a jump that never speeds up is accepted silently": {
			{0, at(nyxGate), ""}, {10, at(gate), ""}, {30010, at(gate), ""}, {30100, at(planet), ""}, {30600, at(planet), "Stanton1"},
		},
	} {
		t.Run(name, func(t *testing.T) { run(t, New(), steps) })
	}
}

// toward is a frame of quantum travel to a place, with the seconds left.
func toward(id string, eta float32) func(*sctel.Frame) {
	return func(f *sctel.Frame) {
		q := f.Vehicle.State.QuantumTravel
		q.State, q.EtaSeconds = traveling, &eta
		q.Destination = &telemetryv1.LocationName{Id: id, DisplayName: id}
	}
}

func TestApproach(t *testing.T) {
	nyx, levski := []string{"NyxSolarSystem"}, []string{"NyxSolarSystem", "Levski"}
	for name, steps := range map[string][]step{
		"a place that is still far away, once": {
			{0, at(nyx), ""}, {100, at(nyx, toward("Levski", 3)), ""}, {3000, at(nyx, toward("Levski", .1)), ""},
			{3100, at(nyx, quantumIs(cooldown)), ""}, {3599, at(nyx), ""}, {3600, at(nyx), "Levski"}, {3650, at(nyx), ""},
			{95000, at(levski), ""}, {95500, at(levski), ""}, {96000, at(levski), ""},
		},
		"a city, instead of its planet": {
			{0, at(space), ""}, {50, at(space, toward("Lorville", .05)), ""}, {100, at(planet), ""}, {650, at(planet), "Lorville"},
			{700, at(planet), ""}, {5000, at(city), ""}, {5500, at(city), ""},
		},
		"a place the location already names": {
			{0, at(space), ""}, {50, at(planet, toward("Stanton1", .6)), ""}, {600, at(planet, toward("Stanton1", .05)), ""},
			{650, at(planet, quantumIs(cooldown)), "Stanton1"}, {1200, at(planet), ""},
		},
		"nothing when the travel is cut short": {
			{0, at(nyx), ""}, {100, at(nyx, toward("Levski", 60)), ""}, {150, at(nyx, quantumIs(cooldown)), ""}, {900, at(nyx), ""},
			{9000, at(levski), ""}, {9500, at(levski), "Levski"},
		},
		"nothing when the player leaves the seat": {
			{0, at(nyx), ""}, {100, at(nyx, toward("Levski", .1)), ""},
			{150, at(nyx, func(f *sctel.Frame) { f.Vehicle = nil }), ""}, {200, at(nyx), ""}, {900, at(nyx), ""},
		},
		"nothing while the location stays unknown": {
			{0, at(nyx), ""}, {100, at(nyx, toward("Levski", .1)), ""}, {200, at(nil), ""}, {5300, at(nyx), ""}, {5900, at(nyx), ""},
		},
	} {
		t.Run(name, func(t *testing.T) { run(t, New(), steps) })
	}

	// From a recording at Port Tressler: the game reports only the system as
	// the ship drops out, and microTech two seconds later.
	stanton, mt := []string{"StantonSolarSystem"}, []string{"StantonSolarSystem", "Stanton4"}
	port := []string{"StantonSolarSystem", "Stanton4", "PortTressler"}
	crusader := []string{"StantonSolarSystem", "Stanton2"}
	dropOut := []step{
		{0, at(stanton), ""}, {100, at(stanton, toward("PortTressler", .1)), ""},
		{200, at(stanton, quantumIs(cooldown)), ""}, {700, at(stanton), "PortTressler"},
	}
	for name, steps := range map[string][]step{
		"the planet of a station is on the way": {
			{2700, at(mt), ""}, {3200, at(mt), ""}, {9000, at(port), ""}, {9500, at(port), ""}, {9600, at(port), ""},
		},
		"a hangar inside the station is not on the way": {
			{2700, at(append(port, "Hangar")), ""}, {3200, at(append(port, "Hangar")), "Hangar"},
		},
		"somewhere else, after a while, is": {
			{20000, at(crusader), ""}, {20500, at(crusader), "Stanton2"},
			// So the station is new again once the cooldown is over.
			{80000, at(mt), ""}, {80500, at(mt), "Stanton4"}, {81000, at(port), ""}, {81500, at(port), "PortTressler"},
		},
	} {
		t.Run(name, func(t *testing.T) { run(t, New(), append(slices.Clone(dropOut), steps...)) })
	}

	t.Run("the path to a place seen before", func(t *testing.T) {
		d := New()
		calliope := []string{"StantonSolarSystem", "Stanton4", "Stanton4a"}
		run(t, d, []step{{0, at(stanton), ""}, {100, at(calliope), ""}, {600, at(calliope), "Stanton4a"}})
		d.Reset() // a reconnect keeps what was seen
		start := time.Unix(1_800_000_000, 0)
		var path Path
		for i, f := range []*sctel.Frame{at(stanton), at(stanton, toward("Stanton4a", .1)), at(stanton), at(stanton)} {
			path, _ = d.Next(f, start.Add(time.Duration(70+i)*time.Second))
		}
		if want := []string{"StantonSolarSystem", "Stanton4", "Stanton4a"}; !slices.Equal(ids(path), want) {
			t.Errorf("announced %v, want %v", ids(path), want)
		}
	})

	d := New()
	start := time.Unix(1_800_000_000, 0)
	d.Next(at(nyx), start)
	d.Next(at(nyx, toward("Levski", 0)), start.Add(time.Second))
	d.Next(at(nyx), start.Add(2*time.Second))
	path, _ := d.Next(at(nyx), start.Add(3*time.Second))
	if len(path) != 2 || path.Around()[0].ID != "NyxSolarSystem" {
		t.Errorf("Levski is announced as %v", path)
	}
}

func ids(p Path) []string {
	var out []string
	for _, x := range p {
		out = append(out, x.ID)
	}
	return out
}

func TestCooldown(t *testing.T) {
	visit := func(ms int, want string) []step {
		return []step{{ms - 1200, at(space), ""}, {ms - 600, at(space), ""}, {ms - 500, at(planet), ""}, {ms, at(planet), want}}
	}
	d := New()
	run(t, d, []step{{0, at(space), ""}})
	run(t, d, visit(2000, "Stanton1"))
	run(t, d, visit(61999, ""))
	run(t, d, visit(64000, "Stanton1"))
	d.Cooldown = 0
	run(t, d, visit(66000, "Stanton1"))
}

func TestZeroDetector(t *testing.T) {
	run(t, new(Detector), []step{{0, at(space), ""}, {10, at(planet), ""}, {510, at(planet), "Stanton1"}})
}

func TestAround(t *testing.T) {
	path := Path{{"StantonSolarSystem", "Stanton System"}, {"StantonStar", "Stanton"}, {"Stanton4", "microTech"},
		{"a", "Port"}, {"b", ""}, {"c", "Port"}, {"d", "Port"}}
	want := []Place{{"Stanton4", "microTech"}, {"StantonSolarSystem", "Stanton System"}}
	if got := path.Around(); !slices.Equal(got, want) {
		t.Errorf("Around = %v, want %v", got, want)
	}
	if got := (Path{}).Around(); got != nil || (Path{}).Here() != (Place{}) {
		t.Errorf("an empty path has surroundings: %v", got)
	}
}

func TestWhere(t *testing.T) {
	d := New()
	unnamed := at(planet)
	unnamed.Actor.State.Location.Hierarchy[2].DisplayName = " \u00a0"
	if got := d.Where(unnamed).Here().ID; got != "StantonStar" {
		t.Errorf("deepest place without a name: got %q", got)
	}
	if got := d.Where(at(nil)); got != nil {
		t.Errorf("unknown location: got %v", got)
	}
	run(t, d, []step{{0, at(nyxGate), ""}, {10, at(gate), ""}})
	if !d.Jumping() {
		t.Error("a change of system is not a jump")
	}
	run(t, d, []step{{600, at(gate, speed(900)), ""}, {650, at(gate, speed(900)), "StantonSolarSystem"}})
	if d.Jumping() {
		t.Error("still jumping after the exit")
	}
	if got := d.Where(at(gate)).Here().ID; got != "StantonSolarSystem" {
		t.Errorf("fresh out of a jump: got %q", got)
	}
}

func TestPathOfCleansNames(t *testing.T) {
	f := at([]string{"x"})
	f.Actor.State.Location.Hierarchy[0].DisplayName = "  New\u00a0 Babbage "
	if got := PathOf(f).Here().Name; got != "New Babbage" {
		t.Errorf("got %q", got)
	}
}

func TestTrace(t *testing.T) {
	var lines []string
	d := New()
	d.Trace = func(s string) { lines = append(lines, s) }
	stanton, mt := []string{"StantonSolarSystem"}, []string{"StantonSolarSystem", "Stanton4"}
	var steps []step
	for ms := 0; ms < 600; ms += 50 {
		steps = append(steps, step{ms, at(stanton), ""})
	}
	for ms := 600; ms < 2000; ms += 50 {
		steps = append(steps, step{ms, at(stanton, toward("PortTressler", float32(2000-ms)/1000)), ""})
	}
	for ms := 2000; ms < 4000; ms += 50 {
		want := ""
		if ms == 2500 {
			want = "PortTressler"
		}
		steps = append(steps, step{ms, at(stanton, quantumIs(cooldown)), want})
	}
	for ms := 4000; ms < 6000; ms += 50 {
		steps = append(steps, step{ms, at(mt), ""})
	}
	run(t, d, steps)
	want := []string{
		"already at StantonSolarSystem",
		"quantum travel ended at PortTressler",
		"arrived at PortTressler as quantum travel ended, at StantonSolarSystem",
		"settling on Stanton4",
		"Stanton4 is on the way to PortTressler",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("traced\n  %s\nwant\n  %s", strings.Join(lines, "\n  "), strings.Join(want, "\n  "))
	}
}
