package commands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/cwmp/rpc"
)

// Event is something that happened to a command.
type Event interface{ Type() string }

// RPCCompleted: the CPE answered one RPC of a command.
type RPCCompleted struct {
	CommandID string
	DeviceID  string
	SessionID string
	Index     int
	Result    Result
}

// Type implements Event.
func (RPCCompleted) Type() string { return "muster.cwmp.rpc.completed" }

// CommandExpired: a queued command was never sent.
type CommandExpired struct{ Command Command }

// Type implements Event.
func (CommandExpired) Type() string { return "muster.cwmp.command.expired" }

// CommandAborted: the session ended before the command did.
type CommandAborted struct {
	Command  Command
	Answered int
}

// Type implements Event.
func (CommandAborted) Type() string { return "muster.cwmp.command.aborted" }

// Driver runs a device's queued commands when it is in session.
type Driver[A any] struct {
	Queue *Queue
}

// Drive implements cwmp.Driver.
func (d Driver[A]) Drive(ctx context.Context, s *cwmp.Session[A]) error {
	q := d.Queue
	device := s.Device().ID()
	hold := q.cfg.IdleHold
	for {
		c := q.take(device, s.ID())
		if c == nil {
			if !q.waitFor(ctx, device, hold) {
				return nil
			}
			continue
		}
		if err := d.run(ctx, s, c); err != nil {
			return err
		}
		hold = max(c.hold, q.cfg.IdleHold)
	}
}

// run sends a command's RPCs in order and stops at the first fault. An
// error other than a fault means the session is over.
func (d Driver[A]) run(ctx context.Context, s *cwmp.Session[A], c *command) error {
	q := d.Queue
	for i, req := range c.rpcs {
		resp, err := do(ctx, s, req, c.answer)
		result := Result{Method: req.Method()}
		var fault *cwmp.Fault
		switch {
		case errors.As(err, &fault):
			result.Status = "fault"
			result.Fault = toFault(fault)
		case errors.Is(err, cwmp.ErrNoAnswer):
			// The session goes on, but this command cannot.
			q.mu.Lock()
			c.Results[i].Status = "unanswered"
			q.finish(c, Aborted)
			snap := c.snapshot()
			q.mu.Unlock()
			q.cfg.Emit(CommandAborted{Command: snap, Answered: i})
			return nil
		case err != nil:
			q.mu.Lock()
			c.Results[i].Status = "unanswered"
			q.finish(c, Aborted)
			snap := c.snapshot()
			q.mu.Unlock()
			q.cfg.Emit(CommandAborted{Command: snap, Answered: i})
			return err
		default:
			parsed, perr := parse(req.Method(), resp)
			if perr != nil {
				result.Status = "fault"
				result.Fault = &Fault{String: "unreadable response: " + perr.Error()}
			} else {
				result.Status = "completed"
				result.Response = parsed
			}
		}

		q.mu.Lock()
		c.Results[i] = result
		if result.Status == "fault" {
			q.finish(c, Faulted)
		} else if i == len(c.rpcs)-1 {
			q.finish(c, Completed)
		}
		q.mu.Unlock()
		q.cfg.Emit(RPCCompleted{CommandID: c.ID, DeviceID: c.DeviceID, SessionID: s.ID(), Index: i, Result: result})
		if result.Status == "fault" {
			return nil
		}
	}
	return nil
}

// do sends one RPC, giving the CPE answer as long to answer when set.
func do[A any](ctx context.Context, s *cwmp.Session[A], req rpc.Request, answer time.Duration) (*cwmp.Response, error) {
	if answer > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, answer)
		defer cancel()
	}
	return s.Do(ctx, req)
}

func parse(method string, resp *cwmp.Response) (any, error) {
	if want := method + "Response"; resp.Method != want {
		return nil, fmt.Errorf("%s answered with %s", method, resp.Method)
	}
	return methods[method].parse(resp.InnerXML)
}

func toFault(f *cwmp.Fault) *Fault {
	out := &Fault{Code: f.FaultCode, String: f.FaultString}
	for _, p := range f.SetParameterValuesFaults {
		out.ParameterFaults = append(out.ParameterFaults, ParameterFault{Name: p.ParameterName, Code: p.FaultCode, String: p.FaultString})
	}
	return out
}
