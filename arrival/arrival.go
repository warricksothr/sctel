// Package arrival decides when the player has arrived somewhere.
//
// The game reports where the player is about 20 times a second, and the raw
// location is not an arrival signal. It flickers while a ship crosses a
// boundary, it names the destination before quantum travel ends, and it
// changes system inside a jump tunnel. A Detector turns that into one arrival
// per place.
//
// The location also changes late for a place that ships drop out of quantum
// travel far from, such as Levski. With Detector.Approach set, the end of the
// travel counts as the arrival there, and what the location reaches in the
// next few seconds is taken to be on the way.
//
// The rules are a port of the ones in Star Big Title by GrakePCH
// (https://github.com/GrakePch/star-big-title), used under its MIT license.
package arrival

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/warricksothr/sctel"
	"github.com/warricksothr/sctel/telemetryv1"
)

const (
	// settle is how long a location must hold still before it counts.
	settle = 500 * time.Millisecond
	// exitTimeout is how long to wait for a ship to leave a jump tunnel
	// before treating the new system as somewhere it already was.
	exitTimeout = 30 * time.Second
	// exitSpeed, in m/s, is what a ship does as a tunnel throws it out.
	exitSpeed = 500

	// onTime is how far from its planned end a travel may stop and still have
	// reached its destination.
	onTime = 1500 * time.Millisecond
	// approachTimeout is how long an approach waits for a known location.
	approachTimeout = 5 * time.Second
	// onTheWay is how long after an approach the location is still taken to
	// be catching up. Dropping out at Port Tressler, the game can put the
	// player at microTech two seconds later.
	onTheWay = 10 * time.Second
	// maxKnown bounds the paths a Detector remembers. The game has far fewer
	// named places than this.
	maxKnown = 4096

	// DefaultCooldown is the Cooldown of a Detector from New.
	DefaultCooldown = time.Minute
)

var (
	systemID  = regexp.MustCompile(`(?i)SolarSystem$`)
	starID    = regexp.MustCompile(`(?i)Star$`)
	gatewayID = regexp.MustCompile(`(?i)^RR_JP_`)
	gateway   = regexp.MustCompile(`(?i)\bGateway$`)
)

// Place is a named location. ID is stable and does not depend on the
// player's language. Name is what the player sees.
type Place struct {
	ID   string
	Name string
}

// IsSystem reports whether the place is a whole star system.
func (p Place) IsSystem() bool { return systemID.MatchString(p.ID) }

// IsStar reports whether the place is a system's star. The game puts it
// between the system and its planets, under nearly the same name.
func (p Place) IsStar() bool { return starID.MatchString(p.ID) }

// IsGateway reports whether the place is a jump point station.
func (p Place) IsGateway() bool { return gatewayID.MatchString(p.ID) || gateway.MatchString(p.Name) }

// Path is where something is, outermost first: system, star, planet, moon,
// then the local place. An empty Path means the location is unknown.
type Path []Place

// Here returns the most specific place, or the zero Place for an empty path.
func (p Path) Here() Place {
	if len(p) == 0 {
		return Place{}
	}
	return p[len(p)-1]
}

// Around returns the places surrounding Here, nearest first. It leaves out
// the star, places without a name, and a name that repeats the one before it.
func (p Path) Around() []Place {
	var out []Place
	last := p.Here().Name
	for i := len(p) - 2; i >= 0; i-- {
		if p[i].IsStar() || p[i].Name == "" || p[i].Name == last {
			continue
		}
		out = append(out, p[i])
		last = p[i].Name
	}
	return out
}

// PathOf returns where the player is in a frame.
func PathOf(f *sctel.Frame) Path {
	var path Path
	for _, l := range f.GetActor().GetState().GetLocation().GetHierarchy() {
		path = append(path, placeOf(l))
	}
	return path
}

func placeOf(l *telemetryv1.LocationName) Place {
	// Names can carry doubled and non-breaking spaces.
	return Place{ID: l.GetId(), Name: strings.Join(strings.Fields(l.GetDisplayName()), " ")}
}

// Detector finds arrivals in a sequence of frames from one connection. Use a
// new one, or Reset, after a reconnect. The zero value has no cooldown. It is
// not safe for concurrent use.
type Detector struct {
	// Cooldown is how long a place stays quiet after it was announced.
	Cooldown time.Duration

	// Approach announces the destination of a quantum travel when the travel
	// ends there, without waiting for the game to put the player at the place.
	// The path is the one the destination was last seen at, or else the
	// player's location with the destination added. Any other arrival in the
	// next few seconds is on the way and not announced, unless it is inside
	// the destination.
	Approach bool

	// Trace, if set, is told why the Detector did what it did, once each time
	// it decides something: a location settling, an arrival held back, a
	// travel ending. The sentences are for people and may change.
	Trace func(string)

	travel     *travel
	approach   *approach
	approached *approached // announced on approach, and not reached yet

	known map[string]Path // the last path seen to each place, by its ID

	recent   map[string]time.Time
	current  []string // IDs of the location last accepted; nil until known
	pending  []string // a different location, waiting to settle
	since    time.Time
	deferred bool // current is a new arrival, held until quantum travel ends
	jump     *jump
	exit     *exit
}

// jump is a change of system that has not been confirmed by leaving the tunnel.
type jump struct {
	system string
	start  time.Time
	fast   int // consecutive frames above exitSpeed
}

// travel is a quantum travel in progress.
type travel struct {
	to  Place
	end time.Time // as planned
}

// approach is a destination that a travel has just ended at.
type approach struct {
	to    Place
	since time.Time
}

// approached is a destination announced as a travel ended.
type approached struct {
	to Place
	at time.Time
}

// exit is the system a ship last jumped into, until it goes anywhere else.
type exit struct {
	system  Place
	gateway string
}

// New returns a Detector with DefaultCooldown that announces approaches.
func New() *Detector { return &Detector{Cooldown: DefaultCooldown, Approach: true} }

// Reset forgets where the player is, so that the next location is taken as
// where they already were. Cooldowns are kept, and so are the paths seen to
// places.
func (d *Detector) Reset() {
	if d.current != nil {
		d.tracef("starting over: the player may be anywhere")
	}
	d.current, d.pending, d.deferred, d.jump, d.exit = nil, nil, false, nil, nil
	d.travel, d.approach, d.approached = nil, nil, nil
}

// Next takes the next frame and the time it arrived. When the player has just
// arrived somewhere it returns the path to that place and true.
//
// The first location after a connection, a respawn or a loading screen is
// where the player already was, so it is not an arrival.
func (d *Detector) Next(f *sctel.Frame, now time.Time) (Path, bool) {
	path, ok := d.reached(f, now)
	if !d.Approach {
		return path, ok
	}
	d.follow(f, now)
	if d.approach != nil {
		here := PathOf(f)
		to := d.approach.to
		switch waited := now.Sub(d.approach.since); {
		case slices.ContainsFunc(here, func(p Place) bool { return p.ID == to.ID }):
			d.approach = nil // the location was not late after all
			d.tracef("the location already names %s", name(to))
		case waited >= approachTimeout:
			d.approach = nil
			d.tracef("not announcing %s: the location never settled", name(to))
		case waited < settle || len(here) == 0 || d.jump != nil || f.GetGame().GetMenuOpen():
			// Whatever was reached is on the way, such as the planet of a
			// city, and the destination is about to say so.
			return nil, false
		default:
			d.approach = nil
			if path, ok = d.announce(d.pathTo(here, to), now); ok {
				d.approached = &approached{to: to, at: now}
				d.tracef("arrived at %s as quantum travel ended, at %s", name(to), name(here.Here()))
			}
			return path, ok
		}
	}
	if !ok || d.approached == nil {
		return path, ok
	}
	to := d.approached.to
	switch here := name(path.Here()); {
	case path.Here().ID == to.ID:
		// The location has caught up with what was announced.
		d.approached = nil
		d.tracef("the location caught up with %s", here)
		return nil, false
	case slices.ContainsFunc(path, func(p Place) bool { return p.ID == to.ID }):
		// Somewhere inside it, such as a hangar.
		d.approached = nil
	case now.Sub(d.approached.at) < onTheWay:
		// On the way, such as the planet of a station.
		d.tracef("%s is on the way to %s", here, name(to))
		return nil, false
	default:
		// The player went somewhere else instead.
		d.approached = nil
		d.tracef("%s instead of %s", here, name(to))
	}
	return path, ok
}

// pathTo returns the path to a place a travel ended at. The game names only
// the place, so the rest comes from the last time the player was there, or
// else from where the player is now.
func (d *Detector) pathTo(here Path, to Place) Path {
	if p, ok := d.known[to.ID]; ok && p[0].ID == here[0].ID {
		return append(slices.Clone(p[:len(p)-1]), to)
	}
	return append(here, to)
}

// learn remembers the path to every place in a path.
func (d *Detector) learn(path Path) {
	if d.known == nil || len(d.known) >= maxKnown {
		d.known = make(map[string]Path)
	}
	for i, p := range path {
		if p.ID != "" && p.Name != "" {
			d.known[p.ID] = slices.Clone(path[:i+1])
		}
	}
}

// follow watches for a quantum travel that ends where it was going.
func (d *Detector) follow(f *sctel.Frame, now time.Time) {
	q := f.GetVehicle().GetState().GetQuantumTravel()
	switch q.GetState() {
	case telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_TRAVELING:
		d.approach, d.approached = nil, nil
		if to := placeOf(q.GetDestination()); to.ID != "" && to.Name != "" && q.EtaSeconds != nil {
			// The game clears the time left early when a travel is cut short,
			// which leaves the last plan standing, still in the future.
			d.travel = &travel{to: to, end: now.Add(time.Duration(float64(q.GetEtaSeconds()) * float64(time.Second)))}
		}
	case telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_IDLE,
		telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_COOLDOWN:
		switch t := d.travel; {
		case t == nil:
		case t.end.Sub(now) <= onTime && now.Sub(t.end) <= approachTimeout:
			d.approach = &approach{to: t.to, since: now}
			d.tracef("quantum travel ended at %s", name(t.to))
		default:
			d.tracef("quantum travel to %s ended %s from its planned end", name(t.to), t.end.Sub(now).Round(100*time.Millisecond).Abs())
		}
		d.travel = nil
	default:
		d.travel = nil
	}
}

// reached finds arrivals in the location alone.
func (d *Detector) reached(f *sctel.Frame, now time.Time) (Path, bool) {
	pending, since, deferred := d.pending, d.since, d.deferred
	d.pending, d.deferred = nil, false

	if f.GetGame().GetState() != telemetryv1.GameState_GAME_STATE_IN_GAME || f.GetActor() == nil || lifeChanged(f) {
		d.Reset()
		return nil, false
	}
	path := PathOf(f)
	if len(path) == 0 || slices.ContainsFunc(path, func(p Place) bool { return p.ID == "" }) {
		if d.jump != nil {
			d.jump.fast = 0
		}
		return nil, false
	}
	ids := make([]string, len(path))
	for i, p := range path {
		ids[i] = p.ID
	}
	menu := f.GetGame().GetMenuOpen()

	// The system changes inside the tunnel. The origin stays current until
	// the ship is out, so flipping back to it cancels the jump.
	if len(d.current) > 0 && d.current[0] != ids[0] && (Place{ID: d.current[0]}).IsSystem() && path[0].IsSystem() {
		return d.leaveTunnel(f, path, ids, now)
	}
	d.jump = nil
	if d.current == nil || menu {
		switch {
		case d.current == nil:
			d.tracef("already at %s", name(path.Here()))
		case !slices.Equal(d.current, ids):
			d.tracef("%s, behind the menu", name(path.Here()))
		}
		d.current = ids
		d.learn(path)
		if !d.atExit(path) {
			d.exit = nil
		}
		return nil, false
	}
	here := path.Here()
	if here.Name == "" {
		return nil, false
	}
	// Moving outward, from a city to its planet, is leaving rather than
	// arriving. It still changes where the next arrival is measured from.
	outward := len(ids) <= len(d.current) && slices.Equal(ids, d.current[:len(ids)])
	if outward && len(ids) == len(d.current) {
		if !deferred {
			return nil, false
		}
	} else {
		if !slices.Equal(pending, ids) {
			since = now
			d.tracef("settling on %s", name(here))
		}
		if now.Sub(since) < settle {
			d.pending, d.since = ids, since
			return nil, false
		}
		d.current = ids
		d.learn(path)
		if d.atExit(path) {
			if here.IsGateway() {
				d.exit.gateway = here.ID
			}
			d.tracef("%s is where the jump came out", name(here))
			return nil, false
		}
		d.exit = nil
		if outward {
			d.tracef("leaving, for %s", name(here))
			return nil, false
		}
	}
	if quantum(f) == telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_TRAVELING {
		if !deferred {
			d.tracef("%s waits for quantum travel to end", name(here))
		}
		d.deferred = true
		return nil, false
	}
	return d.announce(path, now)
}

// Jumping reports whether the ship appears to be inside a jump tunnel: the
// system has changed, and the ship has not come out yet.
func (d *Detector) Jumping() bool { return d.jump != nil }

// Where returns the path to name when asked where the player is now, whether
// or not they just arrived. It is the deepest named place, except that a ship
// fresh out of a jump tunnel is in the system rather than at its gateway. An
// empty Path means the frame does not say.
func (d *Detector) Where(f *sctel.Frame) Path {
	path := PathOf(f)
	if len(path) > 0 && d.atExit(path) && d.exit.system.Name != "" {
		return path[:1]
	}
	for i := len(path) - 1; i >= 0; i-- {
		if path[i].Name != "" {
			return path[:i+1]
		}
	}
	return nil
}

// leaveTunnel waits for two frames at the speed a tunnel throws ships out.
func (d *Detector) leaveTunnel(f *sctel.Frame, path Path, ids []string, now time.Time) (Path, bool) {
	system := path[0]
	if d.jump == nil || d.jump.system != system.ID {
		d.jump = &jump{system: system.ID, start: now}
		d.tracef("a jump into %s; waiting to leave the tunnel", name(system))
	}
	speed := float64(f.GetVehicle().GetState().GetFlight().GetInstruments().GetSpeed())
	// The game reports the largest float when an instrument has no reading.
	if speed > exitSpeed && speed < math.MaxFloat32/2 && !f.GetGame().GetMenuOpen() &&
		quantum(f) != telemetryv1.QuantumTravelState_QUANTUM_TRAVEL_STATE_TRAVELING {
		d.jump.fast++
	} else {
		d.jump.fast = 0
	}
	elapsed := now.Sub(d.jump.start)
	expired := elapsed >= exitTimeout
	if !expired && (elapsed < settle || d.jump.fast < 2 || system.Name == "") {
		return nil, false
	}
	// Accept the location even on a timeout, so the gateway is not announced
	// late.
	d.current, d.jump = ids, nil
	d.learn(path)
	d.exit = &exit{system: system}
	if i := slices.IndexFunc(path, Place.IsGateway); i >= 0 {
		d.exit.gateway = path[i].ID
	}
	if expired {
		d.tracef("never saw the ship leave the tunnel; taking %s as where it already was", name(system))
		return nil, false
	}
	return d.announce(path[:1], now)
}

// atExit reports whether path is still the place a jump came out at.
func (d *Detector) atExit(path Path) bool {
	if d.exit == nil || d.exit.system.ID != path[0].ID {
		return false
	}
	here := path.Here()
	return len(path) == 1 || here.IsStar() ||
		here.IsGateway() && (d.exit.gateway == "" || d.exit.gateway == here.ID)
}

func (d *Detector) announce(path Path, now time.Time) (Path, bool) {
	id := path.Here().ID
	if at, ok := d.recent[id]; ok && now.Sub(at) < d.Cooldown {
		d.tracef("%s was announced %s ago", name(path.Here()), now.Sub(at).Round(time.Second))
		return nil, false
	}
	if d.recent == nil {
		d.recent = make(map[string]time.Time)
	}
	d.recent[id] = now
	return path, true
}

func (d *Detector) tracef(format string, args ...any) {
	if d.Trace != nil {
		d.Trace(fmt.Sprintf(format, args...))
	}
}

// name is how a trace names a place.
func name(p Place) string {
	if p.Name == "" {
		return p.ID
	}
	return p.Name
}

func quantum(f *sctel.Frame) telemetryv1.QuantumTravelState {
	return f.GetVehicle().GetState().GetQuantumTravel().GetState()
}

func lifeChanged(f *sctel.Frame) bool {
	return slices.ContainsFunc(f.GetEvents().GetEvents(), func(e *telemetryv1.GameEvent) bool {
		switch e.GetType() {
		case telemetryv1.GameEvent_GAME_EVENT_TYPE_ACTOR_SPAWN,
			telemetryv1.GameEvent_GAME_EVENT_TYPE_ACTOR_DEAD,
			telemetryv1.GameEvent_GAME_EVENT_TYPE_ACTOR_RESPAWN:
			return true
		}
		return false
	})
}
