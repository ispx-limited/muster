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

	// CPETimeout is how long the CPE has to send its next request after
	// each response. Default 30s.
	CPETimeout time.Duration
	// HoldTimeout is how long a CPE's request is held open while the
	// driver decides what to send. Default 30s.
	HoldTimeout time.Duration
	// SessionTimeout bounds a whole session. Default 5m.
	SessionTimeout time.Duration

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
		cfg.Metrics = noMetrics{}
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
	if cfg.CPETimeout <= 0 {
		cfg.CPETimeout = 30 * time.Second
	}
	if cfg.HoldTimeout <= 0 {
		cfg.HoldTimeout = 30 * time.Second
	}
	if cfg.SessionTimeout <= 0 {
		cfg.SessionTimeout = 5 * time.Minute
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
	// A session whose CPE timer has fired is over, whatever the map says.
	if s != nil && !s.stopCPETimer() {
		s = nil
	}

	// Challenge before reading the body of a request that opens a
	// session without a credential: it is the first request of every
	// Digest session, and its body is about to be sent again.
	if h.cfg.Auth != nil && s == nil && r.ContentLength != 0 && r.Header.Get("Authorization") == "" {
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

	if len(body) == 0 {
		h.emptyPost(w, r, s, hadCookie)
		return
	}
	if s != nil {
		s.mu.Lock()
		state := s.state
		s.mu.Unlock()
		switch state {
		case stateAwaiting:
			h.answer(w, r, s, body)
			return
		case stateHeld:
			http.Error(w, "a request for this session is already open", http.StatusConflict)
			return
		}
	}
	h.request(w, r, s, body)
}

// request handles a CPE's own request: an Inform, or within a session
// one of the RPCs a CPE may send the ACS.
func (h *Handler[A]) request(w http.ResponseWriter, r *http.Request, s *Session[A], body []byte) {
	if s == nil && bytes.Contains(body, informSniff) {
		h.mu.Lock()
		draining := h.draining
		h.mu.Unlock()
		if draining {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "this instance is stopping", http.StatusServiceUnavailable)
			return
		}
		gate := h.adm.admit(body)
		if gate == nil {
			h.cfg.Metrics.InformShed()
			w.Header().Set("Retry-After", "5")
			http.Error(w, "inform capacity reached", http.StatusServiceUnavailable)
			return
		}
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
	if !soap.IsCWMPNamespace(ns) {
		h.fault(w, s, cwmpID, ns, soap.FaultMethodNotSupported, "")
		return
	}
	if env.Body.Method == "Inform" {
		h.inform(w, r, s, env, cwmpID, ns)
		return
	}
	if s == nil {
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
		h.fault(w, prev, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse Inform")
		return
	}
	if req.DeviceID.OUI == "" || req.DeviceID.SerialNumber == "" {
		h.fault(w, prev, cwmpID, ns, soap.FaultInvalidArguments, "DeviceId needs an OUI and a SerialNumber")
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
				prev.end(ErrSuperseded)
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
	h.emit(s, SessionStarted{})
	s.armCPETimer()
	h.writeSOAP(w, s.id, resp)
}

func (h *Handler[A]) refuse(w http.ResponseWriter, dev inform.DeviceID, source string, err error) {
	switch {
	case errors.Is(err, auth.ErrStaleNonce):
		h.cfg.Auth.Challenge(w, true)
	case errors.Is(err, auth.ErrMissing):
		h.cfg.Auth.Challenge(w, false)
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

// cpeRPC answers an RPC the CPE sends the ACS within a session, and
// reports it. An acknowledgement never waits on anything: a CPE retries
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
			h.fault(w, s, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse "+method)
			return
		}
		autonomous := method == "AutonomousTransferComplete"
		if autonomous {
			resp, err = rpc.MarshalAutonomousTransferCompleteResponse(cwmpID, ns)
		} else {
			resp, err = rpc.MarshalTransferCompleteResponse(cwmpID, ns)
		}
		h.emit(s, TransferCompleted{Autonomous: autonomous, TransferComplete: *tc})
	case "DUStateChangeComplete", "AutonomousDUStateChangeComplete":
		du, perr := rpc.ParseDUStateChangeComplete(env.Body.InnerXML)
		if perr != nil {
			h.fault(w, s, cwmpID, ns, soap.FaultInvalidArguments, "Failed to parse "+method)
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
	s.armCPETimer()
	h.writeSOAP(w, s.id, resp)
}

func (h *Handler[A]) emptyPost(w http.ResponseWriter, r *http.Request, s *Session[A], hadCookie bool) {
	if s == nil {
		if hadCookie {
			// The session is already over: answering 204 again is what
			// the CPE needs to end its side.
			h.closeSession(w)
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
		s.end(ErrCPEFinished)
		h.closeSession(w)
	default:
		http.Error(w, "a request for this session is already open", http.StatusConflict)
	}
}

// answer hands the CPE's response to the waiting Do and holds the
// request for whatever the driver does next.
func (h *Handler[A]) answer(w http.ResponseWriter, r *http.Request, s *Session[A], body []byte) {
	env, err := soap.Parse(body)
	if err != nil {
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
	hold := time.NewTimer(h.cfg.HoldTimeout)
	defer hold.Stop()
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
	case <-hold.C:
		s.end(ErrHoldTimeout)
		h.closeSession(w)
	case <-s.ended:
		h.closeSession(w)
	case <-r.Context().Done():
		s.end(ErrCPEGone)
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
	// The session's budget, which an RPC given longer to answer extends.
	s.ends = s.started.Add(h.cfg.SessionTimeout)
	s.deadline = time.AfterFunc(h.cfg.SessionTimeout, func() { s.end(ErrSessionTimeout) })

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

// fault answers with a SOAP fault, which TR-069 carries in a 200.
func (h *Handler[A]) fault(w http.ResponseWriter, s *Session[A], cwmpID, ns string, code int, message string) {
	if !soap.IsCWMPNamespace(ns) {
		ns = "urn:dslforum-org:cwmp-1-0"
	}
	body, err := soap.MarshalFault(cwmpID, ns, code, message)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	id := ""
	if s != nil {
		s.armCPETimer()
		id = s.id
	}
	if id != "" {
		h.setCookie(w, id)
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// closeSession ends the CPE's side with an empty 204.
func (h *Handler[A]) closeSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:   CookieName,
		Value:  "",
		Path:   h.cfg.CookiePath,
		MaxAge: -1,
	})
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusNoContent)
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
