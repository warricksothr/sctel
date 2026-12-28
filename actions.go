package sctel

import (
	"context"
	"fmt"
	"time"

	"github.com/warricksothr/sctel/telemetryv1"
)

// Action is something the game lets a program trigger.
type Action struct {
	Name     string // the game's own id, such as v_deploy_landing_system
	Category string
	Holdable bool // whether Hold accepts it
}

// ActionError reports an action the game received and did not perform.
type ActionError struct {
	Action  string
	Status  telemetryv1.TriggerGameActionStatus
	Message string
}

func (e *ActionError) Error() string {
	s := fmt.Sprintf("sctel: action %s: %s", e.Action, e.Status)
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// Actions lists what the game can trigger.
func (c *Client) Actions(ctx context.Context) ([]Action, error) {
	resp, err := c.api.ListTriggerableActions(c.authorize(ctx), &telemetryv1.ListTriggerableActionsRequest{})
	if err != nil {
		return nil, callError(err)
	}
	out := make([]Action, 0, len(resp.GetActions()))
	for _, a := range resp.GetActions() {
		out = append(out, Action{Name: a.GetActionName(), Category: a.GetCategory(), Holdable: a.GetHoldable()})
	}
	return out, nil
}

// Trigger performs an action once, as a key press would. The player must have
// set Game Telemetry Actions to Yes, which is separate from telemetry itself.
//
// Call it only in direct response to something the player did, such as
// pressing a button. The Developer Terms forbid automating play, and that
// includes acting on telemetry: nothing in a frame may lead to a call here.
//
// The error is an *ActionError when the game received the action and did not
// perform it.
func (c *Client) Trigger(ctx context.Context, action string) error {
	return c.trigger(ctx, &telemetryv1.TriggerGameActionRequest{ActionName: action})
}

// Hold performs an action and releases it after d, which the game limits to
// 10 seconds. The rules on Trigger apply here too.
func (c *Client) Hold(ctx context.Context, action string, d time.Duration) error {
	if d < time.Millisecond || d > 10*time.Second {
		return fmt.Errorf("sctel: cannot hold %s for %s: the game allows 1ms to 10s", action, d)
	}
	ms := uint32(d.Milliseconds())
	return c.trigger(ctx, &telemetryv1.TriggerGameActionRequest{ActionName: action, HoldMs: &ms})
}

func (c *Client) trigger(ctx context.Context, req *telemetryv1.TriggerGameActionRequest) error {
	resp, err := c.api.TriggerGameAction(c.authorize(ctx), req)
	if err != nil {
		return callError(err)
	}
	if resp.GetStatus() != telemetryv1.TriggerGameActionStatus_TRIGGER_GAME_ACTION_STATUS_OK {
		return &ActionError{Action: req.GetActionName(), Status: resp.GetStatus(), Message: resp.GetMessage()}
	}
	return nil
}
