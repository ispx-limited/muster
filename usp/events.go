package usp

import (
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
)

// Event is something that happened between the controller and an agent.
type Event interface {
	// Type is the event type, as docs/events.md names it.
	Type() string
}

// Sink receives events. Emit is called from each agent's read loop and
// must not block; it is called from many goroutines at once.
//
// a is the agent the event belongs to, or nil before one is admitted
// (AuthFailed).
type Sink[A any] interface {
	Emit(a *Agent[A], e Event)
}

// AgentConnected: an agent's transport opened.
type AgentConnected struct{}

// Type implements Event.
func (AgentConnected) Type() string { return "muster.usp.agent.connected" }

// AgentDisconnected: an agent's transport closed. A connection replaced
// by a newer one for the same agent is not reported.
type AgentDisconnected struct {
	Reason string
}

// Type implements Event.
func (AgentDisconnected) Type() string { return "muster.usp.agent.disconnected" }

// Notified: the agent sent a Notify. When it asked for a response, the
// NotifyResp has been sent.
type Notified struct {
	MsgID  string
	Notify *uspmsg.Notify
}

// Type implements Event.
func (Notified) Type() string { return "muster.usp.notify" }

// ResponseUnmatched: a response arrived that answers no request the
// controller is waiting on, usually one that has timed out.
type ResponseUnmatched struct {
	MsgID   string
	MsgType string
	// Msg is the response itself, for a host that sent the request with
	// Send.
	Msg *uspmsg.Msg
}

// Type implements Event.
func (ResponseUnmatched) Type() string { return "muster.usp.response.unmatched" }

// AuthFailed: an agent was refused.
type AuthFailed struct {
	EndpointID    string
	SourceAddress string
	Reason        error
}

// Type implements Event.
func (AuthFailed) Type() string { return "muster.auth.failed" }
