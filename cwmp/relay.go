package cwmp

import (
	"bytes"
	"context"
	"net/http"
)

// Relay connects instances that serve one fleet behind a load balancer
// that does not keep a session on one instance. A session lives where
// its Inform arrived; a later request of that session that lands on
// another instance is forwarded there, and the response comes back to
// be written to the CPE. The transport between instances is the host's:
// Herder carries it over NATS.
type Relay interface {
	// Forward hands a request for sessionID to the instance holding it,
	// through that instance's ServeForwarded, and returns its response.
	// ok is false when no instance holds the session. Forward blocks for
	// as long as the owning instance holds the request.
	Forward(ctx context.Context, sessionID string, req ForwardedRequest) (resp ForwardedResponse, ok bool, err error)
	// Started announces that deviceID opened sessionID on this instance,
	// so that another instance's earlier session for it ends, through
	// that instance's SessionStartedElsewhere. It must not block.
	Started(ctx context.Context, deviceID, sessionID string)
}

// ForwardedRequest is what a CPE sent, as one instance hands it to
// another.
type ForwardedRequest struct {
	Header     http.Header
	Body       []byte
	RemoteAddr string
}

// ForwardedResponse is what is to be written back to the CPE.
type ForwardedResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

type forwardedKey struct{}

func forwarded(ctx context.Context) bool { return ctx.Value(forwardedKey{}) != nil }

// forward tries the relay, and reports whether it wrote the response.
func (h *Handler[A]) forward(w http.ResponseWriter, r *http.Request, body []byte) bool {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return false
	}
	resp, ok, err := h.cfg.Relay.Forward(r.Context(), c.Value, ForwardedRequest{Header: r.Header.Clone(), Body: body, RemoteAddr: r.RemoteAddr})
	if err != nil {
		h.cfg.Logger.Warn("cwmp: forwarding to the instance holding the session failed", "err", err)
		return false
	}
	if !ok {
		return false
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.Status)
	_, _ = w.Write(resp.Body)
	return true
}

// ServeForwarded handles a request another instance's Relay forwarded,
// exactly as if the CPE had sent it here. ok is false when this
// instance does not hold the session. It blocks for as long as the
// request is held. A host's relay calls it.
func (h *Handler[A]) ServeForwarded(ctx context.Context, sessionID string, req ForwardedRequest) (resp ForwardedResponse, ok bool) {
	h.mu.Lock()
	_, held := h.sessions[sessionID]
	h.mu.Unlock()
	if !held {
		return ForwardedResponse{}, false
	}
	r, err := http.NewRequestWithContext(context.WithValue(ctx, forwardedKey{}, true), http.MethodPost, "/", bytes.NewReader(req.Body))
	if err != nil {
		return ForwardedResponse{}, false
	}
	r.Header = req.Header.Clone()
	if r.Header == nil {
		r.Header = http.Header{}
	}
	r.RemoteAddr = req.RemoteAddr
	r.ContentLength = int64(len(req.Body))
	rec := &forwardRecorder{header: http.Header{}}
	h.ServeHTTP(rec, r)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return ForwardedResponse{Status: rec.status, Header: rec.header, Body: rec.body.Bytes()}, true
}

// forwardRecorder is the ResponseWriter a forwarded request is served into.
type forwardRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *forwardRecorder) Header() http.Header { return r.header }

func (r *forwardRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *forwardRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(b)
}
