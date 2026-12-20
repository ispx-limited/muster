package cwmp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/ispx-limited/muster/cwmp/inform"
	"github.com/ispx-limited/muster/cwmp/rpc"
	"github.com/ispx-limited/muster/cwmp/soap"
)

var (
	// ErrSessionEnded is returned by Do once the session is over, for
	// whatever reason. Session.Err says which.
	ErrSessionEnded = errors.New("cwmp: session ended")

	// The reasons a session ends other than its driver returning.
	ErrCPEGone     = errors.New("cwmp: the CPE closed the connection")
	ErrCPEFinished = errors.New("cwmp: the CPE ended the session while an RPC was outstanding")
	ErrCPETimeout  = errors.New("cwmp: the CPE did not send its next request within the session TTL")
	ErrHoldTimeout = errors.New("cwmp: the driver neither sent an RPC nor returned in time")
	ErrSuperseded  = errors.New("cwmp: the CPE opened a new session")
	ErrShutdown    = errors.New("cwmp: the server is shutting down")
	ErrRefused     = errors.New("cwmp: the host refused the Inform")

	// ErrNoAnswer is returned by Do when the CPE sent an empty POST
	// instead of answering, with ContinueOnEmptyAnswer set. The session
	// is still open.
	ErrNoAnswer = errors.New("cwmp: the CPE sent no answer")
)

// Fault is a CWMP fault the CPE returned for an RPC. The session stays
// usable after one.
type Fault struct {
	soap.CPEFault
	// Method is the RPC the fault answers.
	Method string
}

func (f *Fault) Error() string {
	return fmt.Sprintf("cwmp: %s fault %d: %s", f.Method, f.FaultCode, f.FaultString)
}

// Response is the CPE's answer to an RPC: the name of the response
// element and its content, for one of the rpc.Parse functions to read.
type Response struct {
	Method   string
	InnerXML []byte
}

// Driver decides what is sent to a CPE during a session. Drive is
// called once per session, when the CPE has sent everything it had to
// send and is ready for the ACS's requests. The session ends when Drive
// returns.
//
// ctx is cancelled when the session ends for any other reason: the CPE
// goes away, a timeout passes, or the server shuts down.
type Driver[A any] interface {
	Drive(ctx context.Context, s *Session[A]) error
}

// DriverFunc adapts a function to a Driver.
type DriverFunc[A any] func(ctx context.Context, s *Session[A]) error

// Drive implements Driver.
func (f DriverFunc[A]) Drive(ctx context.Context, s *Session[A]) error { return f(ctx, s) }

// sessionState is where a session is in its exchange with the CPE.
type sessionState int

const (
	// stateInformed: InformResponse sent. The CPE may send its own
	// requests, then an empty POST.
	stateInformed sessionState = iota
	// stateHeld: a CPE request is held open waiting for the driver.
	stateHeld
	// stateAwaiting: an RPC was sent; the CPE's next request answers it.
	stateAwaiting
)

type reply struct {
	env *soap.Envelope
}

// outbound is an RPC on its way to the CPE. wait is how long the CPE
// has to answer it.
type outbound struct {
	envelope []byte
	wait     time.Duration
}

// maxAnswerWait bounds how long one RPC may wait for its answer.
const maxAnswerWait = time.Hour

// Session is an open CWMP session with one CPE.
type Session[A any] struct {
	id        string
	h         *Handler[A]
	inform    *inform.Request
	ns        string
	admission A
	source    string
	started   time.Time

	ctx    context.Context
	cancel context.CancelFunc

	out       chan outbound // an RPC, from Do to the held request
	in        chan reply    // the CPE's answer, from its request to Do
	ended     chan struct{}
	driveDone chan struct{}

	endOnce sync.Once
	endErr  error

	mu       sync.Mutex
	state    sessionState
	driving  bool
	cpeTimer *time.Timer
	seq      uint64
	sent     int
	faults   int
	driveErr error
}

// ID is the session's identifier, also its cookie value.
func (s *Session[A]) ID() string { return s.id }

// Device is the CPE as its Inform identified it.
func (s *Session[A]) Device() inform.DeviceID { return s.inform.DeviceID }

// Inform is the Inform that opened the session.
func (s *Session[A]) Inform() *inform.Request { return s.inform }

// Namespace is the CWMP namespace the CPE speaks, such as
// urn:dslforum-org:cwmp-1-2.
func (s *Session[A]) Namespace() string { return s.ns }

// Admission is what the Authenticator returned for this CPE.
func (s *Session[A]) Admission() A { return s.admission }

// SourceAddress is where the Inform came from, after trusted proxies.
func (s *Session[A]) SourceAddress() string { return s.source }

// Started is when the Inform was accepted.
func (s *Session[A]) Started() time.Time { return s.started }

// Done is closed when the session ends.
func (s *Session[A]) Done() <-chan struct{} { return s.ended }

// Err is why the session ended: nil when its driver returned nil, the
// driver's error, or one of the Err values in this package. It is nil
// while the session is open.
func (s *Session[A]) Err() error {
	select {
	case <-s.ended:
		return s.endErr
	default:
		return nil
	}
}

// Do sends one RPC to the CPE and returns its response. A CWMP fault
// from the CPE is returned as *Fault, and the session stays usable.
// Any other error means the session is over.
//
// Do is not safe for concurrent use: a CWMP session carries one request
// at a time.
func (s *Session[A]) Do(ctx context.Context, req rpc.Request) (*Response, error) {
	s.mu.Lock()
	s.seq++
	cwmpID := strconv.FormatUint(s.seq, 10)
	s.mu.Unlock()
	return s.DoID(ctx, cwmpID, req)
}

// DoID is Do with the cwmp:ID the RPC is sent under chosen by the
// caller, for a host that numbers a session's RPCs itself.
func (s *Session[A]) DoID(ctx context.Context, cwmpID string, req rpc.Request) (*Response, error) {
	envelope, err := req.Marshal(cwmpID, s.ns)
	if err != nil {
		return nil, fmt.Errorf("cwmp: marshal %s: %w", req.Method(), err)
	}

	// A deadline on ctx is how long the caller will wait for this answer,
	// and the CPE is given that long: a whole-tree read can take minutes.
	wait := s.h.cfg.SessionTTL
	if d, ok := ctx.Deadline(); ok && time.Until(d) > wait {
		wait = min(time.Until(d), maxAnswerWait)
	}

	select {
	case s.out <- outbound{envelope: envelope, wait: wait}:
	case <-s.ended:
		return nil, ErrSessionEnded
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	var r reply
	select {
	case r = <-s.in:
	case <-s.ended:
		return nil, ErrSessionEnded
	case <-ctx.Done():
		// The RPC is on the wire and its answer cannot be matched to
		// anything any more, so the session cannot continue.
		s.end(ctx.Err())
		return nil, ctx.Err()
	}

	if r.env == nil {
		return nil, ErrNoAnswer
	}
	s.h.cfg.Metrics.RPCAnswered(req.Method(), r.env.Body.Method == "Fault")
	if r.env.Body.Method == "Fault" {
		f := &Fault{Method: req.Method()}
		if cpe, err := soap.ParseFault(r.env.Body.InnerXML); err == nil {
			f.CPEFault = *cpe
		} else {
			f.FaultString = "unparseable fault"
		}
		s.mu.Lock()
		s.faults++
		s.mu.Unlock()
		return nil, f
	}
	return &Response{Method: r.env.Body.Method, InnerXML: r.env.Body.InnerXML}, nil
}

// Call sends req and parses the response with parse, one of the rpc
// Parse functions. A response for a different RPC is an error.
func Call[A, R any](ctx context.Context, s *Session[A], req rpc.Request, parse func([]byte) (*R, error)) (*R, error) {
	resp, err := s.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	if want := req.Method() + "Response"; resp.Method != want {
		return nil, fmt.Errorf("cwmp: %s answered with %s", req.Method(), resp.Method)
	}
	return parse(resp.InnerXML)
}

// end closes the session once. err nil means the driver finished.
func (s *Session[A]) end(err error) {
	s.endOnce.Do(func() {
		s.endErr = err
		s.mu.Lock()
		if s.cpeTimer != nil {
			s.cpeTimer.Stop()
		}
		sent, faults := s.sent, s.faults
		s.mu.Unlock()
		close(s.ended)
		s.cancel()
		s.h.forget(s)

		d := time.Since(s.started)
		s.h.cfg.Metrics.SessionEnded(d, err)
		if err == nil {
			s.h.emit(s, SessionCompleted{Duration: d, RequestsSent: sent, Faults: faults})
		} else {
			s.h.emit(s, SessionFailed{Duration: d, RequestsSent: sent, Faults: faults, Reason: err})
		}
	})
}

// discard closes a session that was never accepted, without an event.
func (s *Session[A]) discard() {
	s.endOnce.Do(func() {
		s.endErr = ErrRefused
		close(s.ended)
		s.cancel()
		s.h.forget(s)
	})
}

// armCPETimer starts the wait for the CPE's next request: the session
// TTL, from now.
func (s *Session[A]) armCPETimer() { s.armCPETimerFor(s.h.cfg.SessionTTL) }

// armCPETimerFor starts a wait of d, or of the TTL if that is longer.
func (s *Session[A]) armCPETimerFor(d time.Duration) {
	d = max(d, s.h.cfg.SessionTTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cpeTimer != nil {
		s.cpeTimer.Stop()
	}
	s.cpeTimer = time.AfterFunc(d, func() { s.end(ErrCPETimeout) })
}

// stopCPETimer stops the wait for the CPE's request, which has
// arrived. It reports false if the wait had already run out, and the
// session with it.
func (s *Session[A]) stopCPETimer() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.cpeTimer
	s.cpeTimer = nil
	return t == nil || t.Stop()
}

func (s *Session[A]) startDriver() {
	s.mu.Lock()
	if s.driving {
		s.mu.Unlock()
		return
	}
	s.driving = true
	s.mu.Unlock()
	go func() {
		var err error
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("cwmp: driver panicked: %v", p)
			}
			s.mu.Lock()
			s.driveErr = err
			s.mu.Unlock()
			close(s.driveDone)
		}()
		err = s.h.cfg.Driver.Drive(s.ctx, s)
	}()
}

func (s *Session[A]) driverResult() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.driveErr
}
