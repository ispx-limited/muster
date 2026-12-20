package cwmp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
	"github.com/ispx-limited/muster/cwmp/inform"
	"github.com/ispx-limited/muster/cwmp/rpc"
	"github.com/ispx-limited/muster/cwmp/soap"
)

// CookieName is the session cookie. A load balancer in front of more
// than one instance keeps a session on one instance by it.
const CookieName = "cwmp-session"

const contentType = `text/xml; charset="utf-8"`

// Authenticator admits the CPE that sends an Inform. *auth.Authenticator
// is one; a host can supply its own.
//
// Authenticate's errors are read with errors.Is against the auth
// package's sentinels: ErrMissing and ErrStaleNonce are answered with a
// challenge, ErrRateLimited with a 429, ErrUnavailable with a 503, and
// anything else is a failed authentication.
type Authenticator[A any] interface {
	Authenticate(r *http.Request, id auth.Identity) (A, error)
	Challenge(w http.ResponseWriter, stale bool)
	ClientIP(r *http.Request) string
}

// Config configures a Handler. Only Driver is required.
type Config[A any] struct {
	Driver Driver[A]
	// Auth authenticates each Inform. Nil admits every CPE.
	Auth Authenticator[A]
	// Sink receives events. Nil drops them.
	Sink    Sink[A]
	Metrics Metrics
	Logger  *slog.Logger

	// OnInform runs once the Inform is authenticated and its session
	// open, before the InformResponse is sent: where a host records the
	// device, or refuses it. Returning false refuses the Inform: the hook
	// has written the response itself, and the session is discarded
	// without an event. Nil accepts every authenticated Inform.
	OnInform func(w http.ResponseWriter, r *http.Request, s *Session[A]) bool
	// Relay reaches the instance holding a session this one does not,
	// for a deployment whose load balancer does not keep a session on one
	// instance. Nil: a request for a session held elsewhere is treated as
	// one for a session that is gone.
	Relay Relay

	// MaxBodySize bounds a request body. Default 4 MiB: an Arris
	// NVG578LX answers a GetParameterValues of its WLANConfiguration
	// table with 380 KiB.
	MaxBodySize int64
	// MaxConcurrentInforms bounds the Informs being processed at once.
	// Default 512.
	MaxConcurrentInforms int
	// BootstrapReserve is how many of MaxConcurrentInforms only an
	// Inform carrying 0 BOOTSTRAP may take. Default a quarter; negative
	// for none.
	BootstrapReserve int

	// SessionTTL is how long a session waits for the CPE's next request;
	// each request starts it again, and a session has no limit on its
	// whole length. Default 5m. An RPC whose Do context has a later
	// deadline keeps the session open until then, at most an hour.
	SessionTTL time.Duration
	// HoldTimeout bounds how long a CPE's request is held while the
	// driver decides what to send; past it the session ends. Default
	// 30s. Negative for no bound, for a driver that bounds its own work.
	HoldTimeout time.Duration

	// AcceptOutsideSession answers the RPCs a CPE may send the ACS
	// (TransferComplete, DUStateChangeComplete, their autonomous forms,
	// RequestDownload, GetRPCMethods) when they arrive without a session,
	// and challenges before reading the body only a request that carries
	// no session cookie at all. Off by default: a session starts with an
	// authenticated Inform, and nothing else is answered without one.
	// Herder answers them, so a host taking its place sets this.
	AcceptOutsideSession bool
	// ContinueOnEmptyAnswer keeps the session when the CPE sends an
	// empty POST while an RPC is outstanding: Do returns ErrNoAnswer and
	// the driver carries on. Off by default: an empty POST says the CPE
	// has nothing more to send, and the session ends.
	ContinueOnEmptyAnswer bool

	CookiePath   string
	CookieSecure bool
}

// Handler serves CWMP: it is the http.Handler at the ACS URL.
type Handler[A any] struct {
	cfg Config[A]
	adm *admission

	mu       sync.Mutex
	sessions map[string]*Session[A]
	byDevice map[string]*Session[A]
	draining bool
}

// New returns a Handler.
func New[A any](cfg Config[A]) (*Handler[A], error) {
	if cfg.Driver == nil {
		return nil, errors.New("cwmp: no driver")
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NopMetrics{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.MaxBodySize <= 0 {
		cfg.MaxBodySize = 4 << 20
	}
	if cfg.MaxConcurrentInforms <= 0 {
		cfg.MaxConcurrentInforms = 512
	}
	if cfg.BootstrapReserve == 0 {
		cfg.BootstrapReserve = cfg.MaxConcurrentInforms / 4
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 5 * time.Minute
	}
	if cfg.HoldTimeout == 0 {
		cfg.HoldTimeout = 30 * time.Second
	}
	if cfg.CookiePath == "" {
		cfg.CookiePath = "/"
	}
	return &Handler[A]{
		cfg:      cfg,
		adm:      newAdmission(cfg.MaxConcurrentInforms, cfg.BootstrapReserve),
		sessions: make(map[string]*Session[A]),
		byDevice: make(map[string]*Session[A]),
	}, nil
}

// Sessions is the number of open sessions.
func (h *Handler[A]) Sessions() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions)
}

// InSession reports whether the device with this ID (inform.DeviceID.ID)
// has a session open now.
func (h *Handler[A]) InSession(deviceID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.byDevice[deviceID]
	return ok
}

// Drain stops admitting Informs, answering each with a 503 and
// Retry-After, and waits until the open sessions have ended or ctx ends,
// whichever is first. A session is several requests, so stopping an
// instance without draining cuts every session in progress; a CPE turned
// away retries, and a load balancer sends it elsewhere.
func (h *Handler[A]) Drain(ctx context.Context) {
	h.mu.Lock()
	h.draining = true
	h.mu.Unlock()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for h.Sessions() > 0 {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SessionStartedElsewhere ends this instance's session for deviceID,
// unless it is sessionID. A host whose Relay hears that a device opened
// a session on another instance calls it: a CPE runs one session at a
// time, so the earlier one is over.
func (h *Handler[A]) SessionStartedElsewhere(deviceID, sessionID string) {
	h.mu.Lock()
	s := h.byDevice[deviceID]
	h.mu.Unlock()
	if s != nil && s.id != sessionID {
		s.end(ErrSuperseded)
	}
}

// Shutdown ends every open session. It does not wait for drivers.
func (h *Handler[A]) Shutdown() {
	h.mu.Lock()
	open := make([]*Session[A], 0, len(h.sessions))
	for _, s := range h.sessions {
		open = append(open, s)
	}
	h.mu.Unlock()
	for _, s := range open {
		s.end(ErrShutdown)
	}
}

// ServeHTTP implements http.Handler.
func (h *Handler[A]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s, hadCookie := h.lookup(r)
	// A session whose TTL has run out is over, whatever the map says.
	if s != nil && !s.stopCPETimer() {
		s = nil
	}

	// Challenge before reading the body of a request that opens a
	// session without a credential: it is the first request of every
	// Digest session, and its body is about to be sent again. Accepting
	// RPCs outside a session, only a request with no cookie at all is
	// challenged here, as Herder does: one with a stale cookie is read,
	// and an Inform among them is challenged when it fails to
	// authenticate.
	unopened := s == nil
	if h.cfg.AcceptOutsideSession {
		unopened = !hadCookie
	}
	if h.cfg.Auth != nil && unopened && r.ContentLength != 0 && r.Header.Get("Authorization") == "" {
		h.cfg.Auth.Challenge(w, false)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxBodySize)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		if s != nil {
			s.end(ErrCPEGone)
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			// The session ends here, so it is said where it can be seen.
			h.cfg.Logger.Warn("cwmp: request body over the limit; the session ends",
				"source", h.clientIP(r), "content_length", r.ContentLength, "limit", h.cfg.MaxBodySize)
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	if s == nil && hadCookie && h.cfg.Relay != nil && !forwarded(r.Context()) {
		if h.forward(w, r, body) {
			return
		}
	}

	if len(body) == 0 {
		h.emptyPost(w, r, s, hadCookie)
		return
	}
	if s != nil {
		s.mu.Lock()
		state := s.state
		s.mu.Unlock()
		if state == stateAwaiting {
			h.answer(w, r, s, body)
			return
		}
	}
	h.request(w, r, s, body)
}

// request handles a CPE's own request: an Inform, or within a session
// one of the RPCs a CPE may send the ACS.
func (h *Handler[A]) request(w http.ResponseWriter, r *http.Request, s *Session[A], body []byte) {
	if bytes.Contains(body, informSniff) {
		h.mu.Lock()
		draining := h.draining
		h.mu.Unlock()
		if draining {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "instance is shutting down", http.StatusServiceUnavailable)
			return
		}
	}
	// Only a request that opens a session takes an admission slot: a
	// session's own requests are not shed because one mentions Inform.
	if s == nil && bytes.Contains(body, informSniff) {
		gate := h.adm.admit(body)
		if gate == nil {
			h.cfg.Metrics.InformShed()
			w.Header().Set("Retry-After", "5")
			http.Error(w, "inform capacity reached", http.StatusServiceUnavailable)
			return
		}
		h.cfg.Metrics.InformAdmitted()
		start := time.Now()
		defer func() {
			h.cfg.Metrics.InformHeld(time.Since(start))
			<-gate
		}()
	}

	env, err := soap.Parse(body)
	if err != nil {
		if s != nil {
			s.armCPETimer()
		}
		h.emit(s, RequestRejected{Stage: "envelope", Reason: err})
		http.Error(w, "malformed SOAP envelope", http.StatusBadRequest)
		return
	}
	cwmpID := ""
	if env.Header != nil {
		cwmpID = env.Header.ID
	}
	ns := env.CWMPNamespace()

	if env.Body.ChildCount != 1 {
		h.fault(w, s, cwmpID, ns, soap.FaultInvalidArguments, "SOAP body must contain exactly one RPC element")
		return
	}
	if env.Body.Method == "Inform" && soap.IsCWMPNamespace(ns) {
		h.inform(w, r, s, env, cwmpID, ns)
		return
	}
	// Outside the CWMP namespaces nothing is supported, session or not,
	// and that is said first, as Herder does.
	if !soap.IsCWMPNamespace(ns) {
		h.fault(w, s, cwmpID, ns, soap.FaultMethodNotSupported, "")
		return
	}
	if s == nil && !h.cfg.AcceptOutsideSession {
		// A session starts with an Inform. Nothing else is accepted from a
		// CPE that has not authenticated.
		h.fault(w, nil, cwmpID, ns, soap.FaultRequestDenied, "a session starts with an Inform")
		return
	}
	h.cpeRPC(w, s, env, cwmpID, ns)
}

func (h *Handler[A]) inform(w http.ResponseWriter, r *http.Request, prev *Session[A], env *soap.Envelope, cwmpID, ns string) {
	req, err := inform.ParseInform(env.Body.InnerXML)
	if err != nil {
		h.emit(prev, RequestRejected{Stage: "inform", Reason: err})
		h.fault(w, prev, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse Inform")
		return
	}
	if req.DeviceID.OUI == "" {
		h.fault(w, prev, cwmpID, ns, soap.FaultInvalidArguments, "Missing DeviceId.OUI")
		return
	}
	if req.DeviceID.SerialNumber == "" {
		h.fault(w, prev, cwmpID, ns, soap.FaultInvalidArguments, "Missing DeviceId.SerialNumber")
		return
	}
	codes := make([]string, len(req.Events))
	for i, e := range req.Events {
		codes[i] = e.EventCode
	}
	source := h.clientIP(r)

	var admission A
	if h.cfg.Auth != nil {
		admission, err = h.cfg.Auth.Authenticate(r, auth.Identity{DeviceID: req.DeviceID, EventCodes: codes})
		if err != nil {
			if prev != nil {
				prev.armCPETimer()
			}
			h.refuse(w, req.DeviceID, source, err)
			return
		}
	}
	if prev != nil {
		prev.end(ErrSuperseded)
	}

	resp, err := inform.MarshalInformResponse(cwmpID, ns)
	if err != nil {
		h.cfg.Logger.Error("marshal InformResponse", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s := h.open(req, ns, admission, source)
	if h.cfg.OnInform != nil && !h.cfg.OnInform(w, r, s) {
		s.discard()
		return
	}
	if h.cfg.Relay != nil {
		h.cfg.Relay.Started(context.WithoutCancel(r.Context()), req.DeviceID.ID(), s.id)
	}
	h.emit(s, SessionStarted{})
	s.armCPETimer()
	h.writeSOAP(w, s.id, resp)
}

func (h *Handler[A]) refuse(w http.ResponseWriter, dev inform.DeviceID, source string, err error) {
	switch {
	case errors.Is(err, auth.ErrStaleNonce):
		h.cfg.Auth.Challenge(w, true)
	case errors.Is(err, auth.ErrRateLimited):
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	case errors.Is(err, auth.ErrUnavailable):
		h.cfg.Logger.Error("authentication unavailable", "err", err)
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	default:
		h.emit(nil, AuthFailed{Device: dev, SourceAddress: source, Reason: err})
		h.cfg.Auth.Challenge(w, false)
	}
}

// cpeRPC answers an RPC the CPE sends the ACS, and reports it. s is nil
// for one that arrived outside a session (AcceptOutsideSession). An
// acknowledgement never waits on anything: a CPE retries
// TransferComplete in every session until it is acknowledged.
func (h *Handler[A]) cpeRPC(w http.ResponseWriter, s *Session[A], env *soap.Envelope, cwmpID, ns string) {
	var (
		resp []byte
		err  error
	)
	switch method := env.Body.Method; method {
	case "GetRPCMethods":
		resp, err = rpc.MarshalGetRPCMethodsResponse(cwmpID, ns, rpc.ACSSupportedMethods)
	case "TransferComplete", "AutonomousTransferComplete":
		tc, perr := rpc.ParseTransferComplete(env.Body.InnerXML)
		if perr != nil {
			h.fault(w, s, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse TransferComplete")
			return
		}
		autonomous := method == "AutonomousTransferComplete"
		if autonomous {
			resp, err = rpc.MarshalAutonomousTransferCompleteResponse(cwmpID, ns)
		} else {
			resp, err = rpc.MarshalTransferCompleteResponse(cwmpID, ns)
		}
		h.cfg.Metrics.TransferReported(tc.FaultCode != 0)
		h.emit(s, TransferCompleted{Autonomous: autonomous, TransferComplete: *tc})
	case "DUStateChangeComplete", "AutonomousDUStateChangeComplete":
		du, perr := rpc.ParseDUStateChangeComplete(env.Body.InnerXML)
		if perr != nil {
			h.fault(w, s, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse DUStateChangeComplete")
			return
		}
		autonomous := method == "AutonomousDUStateChangeComplete"
		if autonomous {
			resp, err = rpc.MarshalAutonomousDUStateChangeCompleteResponse(cwmpID, ns)
		} else {
			resp, err = rpc.MarshalDUStateChangeCompleteResponse(cwmpID, ns)
		}
		h.emit(s, DUStateChangeCompleted{Autonomous: autonomous, DUStateChangeComplete: *du})
	case "RequestDownload":
		rd, perr := rpc.ParseRequestDownload(env.Body.InnerXML)
		if perr != nil {
			h.fault(w, s, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse RequestDownload")
			return
		}
		resp, err = rpc.MarshalRequestDownloadResponse(cwmpID, ns)
		h.emit(s, DownloadRequested{RequestDownload: *rd})
	default:
		h.fault(w, s, cwmpID, ns, soap.FaultMethodNotSupported, "")
		return
	}
	if err != nil {
		h.cfg.Logger.Error("marshal response", "method", env.Body.Method, "err", err)
		h.fault(w, s, cwmpID, ns, soap.FaultInternalError, "")
		return
	}
	if s != nil {
		s.armCPETimer()
	}
	// No cookie: the session's was set with the InformResponse, and a
	// minimal CPE cookie parser is asked to read as few as possible.
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp)
}

func (h *Handler[A]) emptyPost(w http.ResponseWriter, r *http.Request, s *Session[A], hadCookie bool) {
	if s == nil {
		if hadCookie {
			// The session is already over: answering 204 again is what
			// the CPE needs to end its side. The cookie is left alone.
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "no active session", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	state := s.state
	if state == stateInformed {
		s.state = stateHeld
	}
	s.mu.Unlock()

	switch state {
	case stateInformed:
		s.startDriver()
		h.pump(w, r, s)
	case stateAwaiting:
		if !h.cfg.ContinueOnEmptyAnswer {
			s.end(ErrCPEFinished)
			h.closeSession(w)
			return
		}
		s.mu.Lock()
		s.state = stateHeld
		s.mu.Unlock()
		select {
		case s.in <- reply{}:
		case <-s.driveDone:
			s.end(s.driverResult())
			h.closeSession(w)
			return
		case <-s.ended:
			h.closeSession(w)
			return
		}
		h.pump(w, r, s)
	default:
		// A request is already held for this session, and the CPE has sent
		// another: the first is taken to be gone, so this one is held in
		// its place.
		h.pump(w, r, s)
	}
}

// answer hands the CPE's response to the waiting Do and holds the
// request for whatever the driver does next.
func (h *Handler[A]) answer(w http.ResponseWriter, r *http.Request, s *Session[A], body []byte) {
	env, err := soap.Parse(body)
	if err != nil {
		h.emit(s, RequestRejected{Stage: "answer", Reason: err})
		s.end(errors.New("cwmp: malformed RPC response"))
		http.Error(w, "malformed SOAP envelope", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.state = stateHeld
	s.mu.Unlock()
	select {
	case s.in <- reply{env: env}:
	case <-s.driveDone:
		s.end(s.driverResult())
		h.closeSession(w)
		return
	case <-s.ended:
		h.closeSession(w)
		return
	}
	h.pump(w, r, s)
}

// pump holds the CPE's request until the driver sends an RPC or
// returns.
func (h *Handler[A]) pump(w http.ResponseWriter, r *http.Request, s *Session[A]) {
	var holdC <-chan time.Time
	if h.cfg.HoldTimeout > 0 {
		hold := time.NewTimer(h.cfg.HoldTimeout)
		defer hold.Stop()
		holdC = hold.C
	}
	select {
	case o := <-s.out:
		s.mu.Lock()
		s.state = stateAwaiting
		s.sent++
		s.mu.Unlock()
		// Armed before the write: a fast CPE can answer before Write
		// returns.
		s.armCPETimerFor(o.wait)
		if err := h.writeRPC(w, r, s.id, o.envelope); err != nil {
			s.end(ErrCPEGone)
		}
	case <-s.driveDone:
		s.end(s.driverResult())
		h.closeSession(w)
	case <-holdC:
		s.end(ErrHoldTimeout)
		h.closeSession(w)
	case <-s.ended:
		h.closeSession(w)
	case <-r.Context().Done():
		// The CPE gave up waiting on this request. The session is not
		// over: its next request takes the place of this one, as Herder
		// lets it, and the TTL ends the session if none comes.
		s.armCPETimer()
	}
}

func (h *Handler[A]) open(req *inform.Request, ns string, admission A, source string) *Session[A] {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session[A]{
		id:        newSessionID(),
		h:         h,
		inform:    req,
		ns:        ns,
		admission: admission,
		source:    source,
		started:   time.Now(),
		ctx:       ctx,
		cancel:    cancel,
		out:       make(chan outbound),
		in:        make(chan reply),
		ended:     make(chan struct{}),
		driveDone: make(chan struct{}),
	}

	device := req.DeviceID.ID()
	h.mu.Lock()
	prev := h.byDevice[device]
	h.sessions[s.id] = s
	h.byDevice[device] = s
	h.mu.Unlock()
	if prev != nil {
		prev.end(ErrSuperseded)
	}
	return s
}

func (h *Handler[A]) forget(s *Session[A]) {
	device := s.inform.DeviceID.ID()
	h.mu.Lock()
	if h.sessions[s.id] == s {
		delete(h.sessions, s.id)
	}
	if h.byDevice[device] == s {
		delete(h.byDevice, device)
	}
	h.mu.Unlock()
}

func (h *Handler[A]) lookup(r *http.Request) (s *Session[A], hadCookie bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	h.mu.Lock()
	s = h.sessions[c.Value]
	h.mu.Unlock()
	return s, true
}

func (h *Handler[A]) emit(s *Session[A], e Event) {
	if h.cfg.Sink != nil {
		h.cfg.Sink.Emit(s, e)
	}
}

func (h *Handler[A]) clientIP(r *http.Request) string {
	if h.cfg.Auth != nil {
		return h.cfg.Auth.ClientIP(r)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// setCookie sends the bare cookie: name, value, path, and Secure where
// TLS is terminated. HttpOnly and SameSite defend a browser and Max-Age
// is enforced here anyway, and each is one more attribute a minimal
// parser in CPE firmware can fail on. A CPE that fails returns no
// cookie, and its empty POST then matches no session: an ARRIS X5042
// informed for hours without completing one.
func (h *Handler[A]) setCookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:   CookieName,
		Value:  id,
		Path:   h.cfg.CookiePath,
		Secure: h.cfg.CookieSecure,
	})
}

func (h *Handler[A]) writeSOAP(w http.ResponseWriter, sessionID string, body []byte) {
	h.setCookie(w, sessionID)
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// writeRPC reports an error when the CPE has gone: either the write
// fails, or net/http has cancelled the request because the client
// closed the connection.
func (h *Handler[A]) writeRPC(w http.ResponseWriter, r *http.Request, sessionID string, body []byte) error {
	h.setCookie(w, sessionID)
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		return err
	}
	return r.Context().Err()
}

// fault answers with a SOAP fault, which TR-069 carries in a 200, in
// the namespace the CPE used and with no cookie.
func (h *Handler[A]) fault(w http.ResponseWriter, s *Session[A], cwmpID, ns string, code int, message string) {
	body, err := soap.MarshalFault(cwmpID, ns, code, message)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if s != nil {
		s.armCPETimer()
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// closeSession ends the CPE's side with an empty 204.
func (h *Handler[A]) closeSession(w http.ResponseWriter) {
	// Expires as well as Max-Age: a CPE cookie parser that knows only
	// one of them still drops the cookie.
	http.SetCookie(w, &http.Cookie{
		Name:    CookieName,
		Value:   "",
		Path:    h.cfg.CookiePath,
		MaxAge:  -1,
		Expires: time.Unix(1, 0),
	})
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusNoContent)
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
