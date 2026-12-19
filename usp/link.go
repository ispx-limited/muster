package usp

import (
	"sync"
	"time"
)

// Link is one agent's open transport. The controller sends the agent
// Records through it and the transport hands it the Records the agent
// sends.
//
// The WebSocket MTP makes its own Links. A host that runs another
// transport (an MQTT client, a message bus) makes one with Connect.
type Link[A any] struct {
	c     *Controller[A]
	agent Agent[A]
	send  func(record []byte) error

	teardown  func()
	closed    chan struct{}
	closeOnce sync.Once
}

// Connect admits an agent reachable over a transport the caller runs.
// The caller has authenticated the agent: agent.EndpointID is who the
// transport says is on the other end, and a Record claiming anyone else
// is dropped.
//
// send delivers one Record and must not block; return ErrBusy when the
// transport cannot take it. teardown, which may be nil, is called once
// when the Link closes.
//
// The returned Link replaces any earlier one for the same agent, which
// is closed without a disconnect being reported.
func (c *Controller[A]) Connect(agent Agent[A], send func(record []byte) error, teardown func()) *Link[A] {
	if agent.Connected.IsZero() {
		agent.Connected = time.Now()
	}
	l := &Link[A]{c: c, agent: agent, send: send, teardown: teardown, closed: make(chan struct{})}
	c.register(l)
	return l
}

// Agent is the agent on the other end.
func (l *Link[A]) Agent() Agent[A] { return l.agent }

// Receive handles one Record from the agent. It runs the controller's
// handling inline, so a transport calls it from its read loop.
func (l *Link[A]) Receive(record []byte) {
	select {
	case <-l.closed:
		return
	default:
	}
	l.c.receive(l, record)
}

// Done is closed when the Link closes.
func (l *Link[A]) Done() <-chan struct{} { return l.closed }

// Close closes the Link and reports the agent disconnected, with reason,
// if it was still the agent's current Link. Requests waiting on it fail
// with ErrDisconnected.
func (l *Link[A]) Close(reason string) {
	l.closeOnce.Do(func() {
		close(l.closed)
		if l.teardown != nil {
			l.teardown()
		}
		l.c.unregister(l, reason)
	})
}

// shut closes a Link a newer one has replaced. The agent never left.
func (l *Link[A]) shut() {
	l.closeOnce.Do(func() {
		close(l.closed)
		if l.teardown != nil {
			l.teardown()
		}
	})
}

func (l *Link[A]) deliver(record []byte) error {
	select {
	case <-l.closed:
		return ErrDisconnected
	default:
	}
	return l.send(record)
}
