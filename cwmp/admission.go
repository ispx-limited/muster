package cwmp

import (
	"bytes"
	"time"
)

// Metrics observes the engine. Every method is called on the path of a
// CPE's request and must not block. Embed NopMetrics to implement only
// some.
type Metrics interface {
	// InformAdmitted: an Inform took an admission slot.
	InformAdmitted()
	// InformShed: an Inform was refused for capacity.
	InformShed()
	// InformHeld: an admitted Inform held its slot for d, and gave it up.
	InformHeld(d time.Duration)
	// RPCAnswered: the CPE answered an RPC the driver sent, with a fault
	// or without.
	RPCAnswered(method string, fault bool)
	// TransferReported: the CPE sent a TransferComplete, with a fault or
	// without.
	TransferReported(fault bool)
	// SessionEnded: a session lasted d. err is nil when it completed.
	SessionEnded(d time.Duration, err error)
}

// NopMetrics observes nothing.
type NopMetrics struct{}

func (NopMetrics) InformAdmitted()                   {}
func (NopMetrics) InformShed()                       {}
func (NopMetrics) InformHeld(time.Duration)          {}
func (NopMetrics) RPCAnswered(string, bool)          {}
func (NopMetrics) TransferReported(bool)             {}
func (NopMetrics) SessionEnded(time.Duration, error) {}

// informSniff and bootstrapSniff decide admission before the body is
// parsed: shedding must cost less than serving, so a refused Inform
// never pays for an XML parse. A false positive only holds a slot for
// one request.
var (
	informSniff    = []byte("Inform")
	bootstrapSniff = []byte("0 BOOTSTRAP")
)

// admission bounds the Informs in flight. Beyond the bound an Inform is
// refused with a 503, which a CPE answers with its session retry
// backoff (TR-069 3.2.1.1). Unbounded admission does not survive a boot
// storm: every session queues behind the rest, each waits past the
// CPE's patience, the CPE retries, and the queue feeds itself while no
// session completes.
//
// A reserve is held back for 0 BOOTSTRAP, so a CPE that has just been
// reset is not starved by a fleet that is merely busy.
type admission struct {
	shared    chan struct{}
	bootstrap chan struct{}
}

func newAdmission(max, reserve int) *admission {
	if reserve >= max {
		reserve = max - 1
	}
	if reserve < 0 {
		reserve = 0
	}
	return &admission{
		shared:    make(chan struct{}, max-reserve),
		bootstrap: make(chan struct{}, reserve),
	}
}

// admit takes a slot for body, or returns nil when it is to be shed.
// The caller releases the returned gate.
func (a *admission) admit(body []byte) chan struct{} {
	select {
	case a.shared <- struct{}{}:
		return a.shared
	default:
	}
	if cap(a.bootstrap) > 0 && bytes.Contains(body, bootstrapSniff) {
		select {
		case a.bootstrap <- struct{}{}:
			return a.bootstrap
		default:
		}
	}
	return nil
}
