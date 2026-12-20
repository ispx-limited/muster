// Package api is the binary's HTTP API, as api/openapi.yaml describes
// it. It reads the store, the command queue and the USP controller, and
// writes nothing a device reports.
//
// Every call but the health check needs a bearer token whose scopes
// cover the operation. Every call that changes something is reported as
// a muster.api.request event naming the token, which is the audit
// record.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/ispx-limited/muster/cmd/muster/internal/commands"
	"github.com/ispx-limited/muster/cmd/muster/internal/events"
	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/usp"
)

// Scope is what a token may do.
type Scope string

const (
	ScopeRead    Scope = "read"
	ScopeCommand Scope = "command"
	ScopeAdmin   Scope = "admin"
)

// Token is one API token.
type Token struct {
	Name   string
	Value  string
	Scopes []Scope
}

// InSession reports whether a CWMP device is in session now.
type InSession interface {
	InSession(deviceID string) bool
}

// Config is what the API serves.
type Config[C, U any] struct {
	Version   string
	Tokens    []Token
	Store     *store.Store
	Queue     *commands.Queue
	Sessions  InSession
	Requester *cwmp.ConnectionRequester
	USP       *usp.Controller[U]
	Bus       *events.Bus
	Logger    *slog.Logger
	// MaxWait caps how long a call waits for a device. Default 60s.
	MaxWait time.Duration
}

type token struct {
	name   string
	scopes map[Scope]bool
}

// Server serves the API.
type Server[C, U any] struct {
	cfg    Config[C, U]
	tokens map[[32]byte]token
	mux    *http.ServeMux
}

// New returns the API.
func New[C, U any](cfg Config[C, U]) *Server[C, U] {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.MaxWait <= 0 {
		cfg.MaxWait = 60 * time.Second
	}
	s := &Server[C, U]{cfg: cfg, tokens: make(map[[32]byte]token), mux: http.NewServeMux()}
	for _, t := range cfg.Tokens {
		scopes := make(map[Scope]bool, len(t.Scopes))
		for _, sc := range t.Scopes {
			scopes[sc] = true
		}
		// Looked up by hash, so finding a token takes the same time
		// whatever is presented.
		s.tokens[sha256.Sum256([]byte(t.Value))] = token{name: t.Name, scopes: scopes}
	}

	s.mux.HandleFunc("GET /v1/health", s.health)

	s.route("GET /v1/cwmp/devices", ScopeRead, "", s.listCWMPDevices)
	s.route("GET /v1/cwmp/devices/{device_id}", ScopeRead, "", s.getCWMPDevice)
	s.route("DELETE /v1/cwmp/devices/{device_id}", ScopeAdmin, "forgetCwmpDevice", s.forgetCWMPDevice)
	s.route("PUT /v1/cwmp/devices/{device_id}/credential", ScopeAdmin, "setCwmpCredential", s.setCWMPCredential)
	s.route("POST /v1/cwmp/devices/{device_id}/commands", ScopeCommand, "sendCwmpCommand", s.sendCWMPCommand)
	s.route("POST /v1/cwmp/devices/{device_id}/connection-request", ScopeCommand, "sendCwmpConnectionRequest", s.connectionRequest)
	s.route("GET /v1/cwmp/commands/{command_id}", ScopeRead, "", s.getCWMPCommand)
	s.route("DELETE /v1/cwmp/commands/{command_id}", ScopeCommand, "cancelCwmpCommand", s.cancelCWMPCommand)

	s.route("GET /v1/usp/agents", ScopeRead, "", s.listUSPAgents)
	s.route("GET /v1/usp/agents/{endpoint_id}", ScopeRead, "", s.getUSPAgent)
	s.route("DELETE /v1/usp/agents/{endpoint_id}", ScopeAdmin, "forgetUspAgent", s.forgetUSPAgent)
	s.route("PUT /v1/usp/agents/{endpoint_id}/credential", ScopeAdmin, "setUspCredential", s.setUSPCredential)
	s.route("POST /v1/usp/agents/{endpoint_id}/requests", ScopeCommand, "sendUspRequest", s.sendUSPRequest)

	s.route("GET /v1/events", ScopeRead, "", s.streamEvents)
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server[C, U]) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

type ctxKey struct{}

type caller struct {
	token     string
	requestID string
}

// route registers h behind the token check. audit, when set, is the
// operation reported in the muster.api.request event of a call that
// succeeds.
func (s *Server[C, U]) route(pattern string, scope Scope, audit string, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		requestID := newRequestID()
		w.Header().Set("Request-Id", requestID)
		bearer, ok := bearerToken(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="muster"`)
			problem(w, r, http.StatusUnauthorized, "No token.")
			return
		}
		t, ok := s.tokens[sha256.Sum256([]byte(bearer))]
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="muster", error="invalid_token"`)
			problem(w, r, http.StatusUnauthorized, "Unknown token.")
			return
		}
		if !t.scopes[scope] {
			problem(w, r, http.StatusForbidden, "This token lacks the "+string(scope)+" scope.")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, caller{token: t.name, requestID: requestID}))
		if audit == "" {
			h(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		h(rec, r)
		if rec.status < 400 {
			s.cfg.Bus.Publish("muster.api.request", "", map[string]any{
				"actor": t.name, "action": audit, "target": r.URL.Path, "request_id": requestID,
			})
		}
	})
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !equalFold(h[:len(prefix)], prefix) {
		return "", false
	}
	return h[len(prefix):], true
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server[C, U]) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.cfg.Version})
}

// problem writes an RFC 9457 problem.
func problem(w http.ResponseWriter, r *http.Request, status int, detail string) {
	body := map[string]any{
		"type":   "about:blank",
		"title":  http.StatusText(status),
		"status": status,
		"detail": detail,
	}
	if c, ok := r.Context().Value(ctxKey{}).(caller); ok {
		body["request_id"] = c.requestID
	} else if id := w.Header().Get("Request-Id"); id != "" {
		body["request_id"] = id
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readJSON decodes a body, refusing unknown fields and anything after
// the value. Bodies are bounded at 1 MiB.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		problem(w, r, http.StatusBadRequest, "The body is not valid: "+err.Error())
		return false
	}
	if dec.More() {
		problem(w, r, http.StatusBadRequest, "The body holds more than one value.")
		return false
	}
	return true
}

func pageParams(w http.ResponseWriter, r *http.Request) (string, int, bool) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			problem(w, r, http.StatusBadRequest, "limit is 1 to 1000.")
			return "", 0, false
		}
		limit = n
	}
	return r.URL.Query().Get("cursor"), limit, true
}

// duration reads an API duration: a number and ms, s, m or h.
func duration(v string, def time.Duration) (time.Duration, error) {
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, errors.New("a duration is a number and ms, s, m or h, such as 30s")
	}
	return d, nil
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func storeError(w http.ResponseWriter, r *http.Request, err error, what string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem(w, r, http.StatusNotFound, "No such "+what+".")
	case errors.Is(err, store.ErrNoKey):
		problem(w, r, http.StatusConflict, "Credentials need a store key: set MUSTER_STORE_KEY.")
	default:
		problem(w, r, http.StatusInternalServerError, "The store could not answer.")
	}
}
