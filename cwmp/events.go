package cwmp

import (
	"time"

	"github.com/ispx-limited/muster/cwmp/inform"
	"github.com/ispx-limited/muster/cwmp/rpc"
)

// Event is something that happened in a CWMP exchange.
type Event interface {
	// Type is the event type, as docs/events.md names it.
	Type() string
}

// Sink receives events. Emit is called on the path of the CPE's
// request, so it must not block: an implementation that does I/O hands
// the event to a buffer and returns. It is called from many goroutines
// at once.
//
// s is the session the event belongs to, or nil for an event before
// one exists (AuthFailed).
type Sink[A any] interface {
	Emit(s *Session[A], e Event)
}

// SessionStarted: an Inform was accepted. The Inform itself is
// s.Inform().
type SessionStarted struct{}

// Type implements Event.
func (SessionStarted) Type() string { return "muster.cwmp.session.started" }

// TransferCompleted: the CPE sent TransferComplete or
// AutonomousTransferComplete. It has been acknowledged.
type TransferCompleted struct {
	Autonomous bool
	rpc.TransferComplete
}

// Type implements Event.
func (TransferCompleted) Type() string { return "muster.cwmp.transfer.completed" }

// DUStateChangeCompleted: the CPE sent DUStateChangeComplete or its
// autonomous form. It has been acknowledged.
type DUStateChangeCompleted struct {
	Autonomous bool
	rpc.DUStateChangeComplete
}

// Type implements Event.
func (DUStateChangeCompleted) Type() string { return "muster.cwmp.du_state_change.completed" }

// DownloadRequested: the CPE sent RequestDownload. It has been
// acknowledged; nothing is downloaded unless a driver sends a Download.
type DownloadRequested struct {
	rpc.RequestDownload
}

// Type implements Event.
func (DownloadRequested) Type() string { return "muster.cwmp.download.requested" }

// SessionCompleted: the driver returned nil and the session closed
// with a 204.
type SessionCompleted struct {
	Duration     time.Duration
	RequestsSent int
	Faults       int
}

// Type implements Event.
func (SessionCompleted) Type() string { return "muster.cwmp.session.completed" }

// SessionFailed: the session ended any other way.
type SessionFailed struct {
	Duration     time.Duration
	RequestsSent int
	Faults       int
	Reason       error
}

// Type implements Event.
func (SessionFailed) Type() string { return "muster.cwmp.session.failed" }

// RequestRejected: a request could not be read. Stage is "envelope"
// for SOAP that does not parse, "inform" for an Inform that does not, and
// "answer" for a CPE's answer to an RPC that does not. The session, when
// there is one, is the event's.
type RequestRejected struct {
	Stage  string
	Reason error
}

// Type implements Event.
func (RequestRejected) Type() string { return "muster.cwmp.request.rejected" }

// AuthFailed: a CPE presented a credential that did not admit it.
type AuthFailed struct {
	Device        inform.DeviceID
	SourceAddress string
	Reason        error
}

// Type implements Event.
func (AuthFailed) Type() string { return "muster.auth.failed" }
