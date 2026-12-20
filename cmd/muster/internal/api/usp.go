package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/usp"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
)

type uspAgent struct {
	EndpointID    string     `json:"endpoint_id"`
	Connected     bool       `json:"connected"`
	Transports    []string   `json:"transports,omitempty"`
	FirstSeen     *time.Time `json:"first_seen,omitempty"`
	LastSeen      *time.Time `json:"last_seen,omitempty"`
	SourceAddress string     `json:"source_address,omitempty"`
}

func (s *Server[C, U]) agent(a store.USPAgent) uspAgent {
	out := uspAgent{EndpointID: a.EndpointID, SourceAddress: a.SourceAddress}
	if !a.FirstSeen.IsZero() {
		first, last := a.FirstSeen, a.LastSeen
		out.FirstSeen, out.LastSeen = &first, &last
	}
	if a.Transport != "" {
		out.Transports = []string{a.Transport}
	}
	if live, ok := s.cfg.USP.Agent(a.EndpointID); ok {
		out.Connected = true
		out.Transports = []string{live.Transport}
		out.SourceAddress = live.SourceAddress
	}
	return out
}

func (s *Server[C, U]) listUSPAgents(w http.ResponseWriter, r *http.Request) {
	cursor, limit, ok := pageParams(w, r)
	if !ok {
		return
	}
	list, next, err := s.cfg.Store.USPAgents(r.Context(), cursor, limit)
	if err != nil {
		storeError(w, r, err, "agent")
		return
	}
	out := make([]uspAgent, len(list))
	for i, a := range list {
		out[i] = s.agent(a)
	}
	body := map[string]any{"agents": out}
	if next != "" {
		body["next_cursor"] = next
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server[C, U]) getUSPAgent(w http.ResponseWriter, r *http.Request) {
	eid := r.PathValue("endpoint_id")
	a, err := s.cfg.Store.USPAgent(r.Context(), eid)
	if errors.Is(err, store.ErrNotFound) {
		if _, live := s.cfg.USP.Agent(eid); live {
			writeJSON(w, http.StatusOK, s.agent(store.USPAgent{EndpointID: eid}))
			return
		}
	}
	if err != nil {
		storeError(w, r, err, "agent")
		return
	}
	writeJSON(w, http.StatusOK, s.agent(a))
}

func (s *Server[C, U]) forgetUSPAgent(w http.ResponseWriter, r *http.Request) {
	eid := r.PathValue("endpoint_id")
	if err := s.cfg.Store.ForgetUSPAgent(r.Context(), eid); err != nil {
		storeError(w, r, err, "agent")
		return
	}
	s.cfg.USP.Disconnect(eid, "forgotten")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server[C, U]) setUSPCredential(w http.ResponseWriter, r *http.Request) {
	var c store.USPCredential
	if !readJSON(w, r, &c) {
		return
	}
	if c.Password == "" && c.CertificateFingerprint == "" {
		problem(w, r, http.StatusBadRequest, "Set a password, a certificate fingerprint, or both.")
		return
	}
	if err := s.cfg.Store.SetUSPCredential(r.Context(), r.PathValue("endpoint_id"), c); err != nil {
		storeError(w, r, err, "agent")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type uspRequest struct {
	Request json.RawMessage `json:"request"`
	Wait    string          `json:"wait"`
}

var (
	protoIn  = protojson.UnmarshalOptions{}
	protoOut = protojson.MarshalOptions{UseProtoNames: true}
)

func (s *Server[C, U]) sendUSPRequest(w http.ResponseWriter, r *http.Request) {
	eid := r.PathValue("endpoint_id")
	var body uspRequest
	if !readJSON(w, r, &body) {
		return
	}
	wait, err := duration(body.Wait, 30*time.Second)
	if err != nil {
		problem(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if wait == 0 || wait > s.cfg.MaxWait {
		wait = s.cfg.MaxWait
	}
	var req uspmsg.Request
	if len(body.Request) == 0 {
		problem(w, r, http.StatusBadRequest, "request is required.")
		return
	}
	if err := protoIn.Unmarshal(body.Request, &req); err != nil {
		problem(w, r, http.StatusBadRequest, "request is not a USP Request: "+err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), wait)
	defer cancel()
	resp, err := s.cfg.USP.Request(ctx, eid, &req)
	var agentErr *usp.Error
	switch {
	case err == nil:
		raw, _ := protoOut.Marshal(resp)
		writeJSON(w, http.StatusOK, map[string]json.RawMessage{"response": raw})
	case errors.As(err, &agentErr):
		writeJSON(w, http.StatusOK, map[string]any{"error": uspError(agentErr)})
	case errors.Is(err, usp.ErrNotARequest):
		problem(w, r, http.StatusBadRequest, "request is not one a controller sends: get, get_supported_dm, get_instances, set, add, delete, operate or get_supported_protocol.")
	case errors.Is(err, usp.ErrNotConnected), errors.Is(err, usp.ErrDisconnected):
		problem(w, r, http.StatusConflict, "The agent is not reachable.")
	case errors.Is(err, usp.ErrBusy):
		problem(w, r, http.StatusServiceUnavailable, "The agent's send buffer is full.")
	case errors.Is(err, context.DeadlineExceeded):
		problem(w, r, http.StatusGatewayTimeout, fmt.Sprintf("The agent did not answer within %s.", wait))
	default:
		problem(w, r, http.StatusInternalServerError, err.Error())
	}
}

func uspError(e *usp.Error) map[string]any {
	out := map[string]any{"err_code": e.Code, "err_msg": e.Message}
	if len(e.ParamErrs) > 0 {
		params := make([]map[string]any, len(e.ParamErrs))
		for i, p := range e.ParamErrs {
			params[i] = map[string]any{"param_path": p.GetParamPath(), "err_code": p.GetErrCode(), "err_msg": p.GetErrMsg()}
		}
		out["param_errs"] = params
	}
	return out
}
