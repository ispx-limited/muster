package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ispx-limited/muster/cmd/muster/internal/commands"
	"github.com/ispx-limited/muster/cmd/muster/internal/store"
)

type cwmpIdentity struct {
	OUI          string `json:"oui"`
	SerialNumber string `json:"serial_number"`
	ProductClass string `json:"product_class,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
}

type cwmpDevice struct {
	ID                   string       `json:"id"`
	Identity             cwmpIdentity `json:"identity"`
	FirstSeen            *time.Time   `json:"first_seen,omitempty"`
	LastInform           *time.Time   `json:"last_inform,omitempty"`
	LastEventCodes       []string     `json:"last_event_codes,omitempty"`
	SourceAddress        string       `json:"source_address,omitempty"`
	InSession            bool         `json:"in_session"`
	ConnectionRequestURL string       `json:"connection_request_url,omitempty"`
	QueuedCommands       int          `json:"queued_commands"`
}

func (s *Server[C, U]) device(d store.CWMPDevice) cwmpDevice {
	first, last := d.FirstSeen, d.LastInform
	return cwmpDevice{
		ID:                   d.ID,
		Identity:             cwmpIdentity{OUI: d.OUI, SerialNumber: d.SerialNumber, ProductClass: d.ProductClass, Manufacturer: d.Manufacturer},
		FirstSeen:            &first,
		LastInform:           &last,
		LastEventCodes:       d.LastEventCodes,
		SourceAddress:        d.SourceAddress,
		InSession:            s.cfg.Sessions.InSession(d.ID),
		ConnectionRequestURL: d.ConnectionRequestURL,
		QueuedCommands:       s.cfg.Queue.Queued(d.ID),
	}
}

func (s *Server[C, U]) listCWMPDevices(w http.ResponseWriter, r *http.Request) {
	cursor, limit, ok := pageParams(w, r)
	if !ok {
		return
	}
	list, next, err := s.cfg.Store.CWMPDevices(r.Context(), cursor, limit)
	if err != nil {
		storeError(w, r, err, "device")
		return
	}
	out := make([]cwmpDevice, len(list))
	for i, d := range list {
		out[i] = s.device(d)
	}
	body := map[string]any{"devices": out}
	if next != "" {
		body["next_cursor"] = next
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server[C, U]) getCWMPDevice(w http.ResponseWriter, r *http.Request) {
	d, err := s.cfg.Store.CWMPDevice(r.Context(), r.PathValue("device_id"))
	if err != nil {
		storeError(w, r, err, "device")
		return
	}
	writeJSON(w, http.StatusOK, s.device(d))
}

func (s *Server[C, U]) forgetCWMPDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device_id")
	if err := s.cfg.Store.ForgetCWMPDevice(r.Context(), id); err != nil {
		storeError(w, r, err, "device")
		return
	}
	s.cfg.Queue.Forget(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server[C, U]) setCWMPCredential(w http.ResponseWriter, r *http.Request) {
	var c store.CWMPCredential
	if !readJSON(w, r, &c) {
		return
	}
	if err := s.cfg.Store.SetCWMPCredential(r.Context(), r.PathValue("device_id"), c); err != nil {
		storeError(w, r, err, "device")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type commandRequest struct {
	RPCs              []commands.RPC `json:"rpcs"`
	ConnectionRequest bool           `json:"connection_request"`
	Wait              string         `json:"wait"`
	ExpiresIn         string         `json:"expires_in"`
	Hold              string         `json:"hold"`
	Timeout           string         `json:"timeout"`
}

// known reports whether a device has connected, now or before.
func (s *Server[C, U]) known(ctx context.Context, id string) (store.CWMPDevice, bool, error) {
	d, err := s.cfg.Store.CWMPDevice(ctx, id)
	if err == nil {
		return d, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return d, false, err
	}
	// The store learns of a new device within a second; the session
	// engine knows at once.
	return store.CWMPDevice{ID: id}, s.cfg.Sessions.InSession(id), nil
}

func (s *Server[C, U]) sendCWMPCommand(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device_id")
	var req commandRequest
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.RPCs) == 0 || len(req.RPCs) > 64 {
		problem(w, r, http.StatusBadRequest, "A command has 1 to 64 RPCs.")
		return
	}
	wait, err1 := duration(req.Wait, 0)
	expires, err2 := duration(req.ExpiresIn, 5*time.Minute)
	hold, err3 := duration(req.Hold, 0)
	answer, err4 := duration(req.Timeout, 0)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		problem(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if wait > s.cfg.MaxWait {
		wait = s.cfg.MaxWait
	}

	d, ok, err := s.known(r.Context(), id)
	if err != nil {
		storeError(w, r, err, "device")
		return
	}
	if !ok {
		problem(w, r, http.StatusNotFound, "No such device.")
		return
	}

	if answer > time.Hour {
		problem(w, r, http.StatusBadRequest, "timeout is at most 1h.")
		return
	}
	cmd, err := s.cfg.Queue.EnqueueWith(id, req.RPCs, commands.Options{Hold: hold, ExpiresIn: expires, AnswerTimeout: answer})
	var invalid *commands.InvalidError
	switch {
	case errors.As(err, &invalid):
		problem(w, r, http.StatusBadRequest, "rpcs["+itoa(invalid.Index)+"]: "+invalid.Error())
		return
	case errors.Is(err, commands.ErrQueueFull):
		problem(w, r, http.StatusTooManyRequests, "The device already has as many queued commands as allowed.")
		return
	case err != nil:
		problem(w, r, http.StatusInternalServerError, err.Error())
		return
	}

	if req.ConnectionRequest && !s.cfg.Sessions.InSession(id) {
		res := s.wake(r.Context(), d)
		s.cfg.Queue.SetConnectionRequest(cmd.ID, res)
	}

	if wait > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), wait)
		defer cancel()
		cmd, _ = s.cfg.Queue.Wait(ctx, cmd.ID)
	} else {
		cmd, _ = s.cfg.Queue.Get(cmd.ID)
	}
	status := http.StatusAccepted
	if cmd.FinishedAt != nil {
		status = http.StatusOK
	}
	writeJSON(w, status, cmd)
}

// wake sends a connection request with the device's last reported URL
// and the credential muster presents to it, and reports the outcome.
func (s *Server[C, U]) wake(ctx context.Context, d store.CWMPDevice) commands.ConnectionRequest {
	if d.ConnectionRequestURL == "" {
		return commands.ConnectionRequest{Status: "unreachable"}
	}
	var user, pass string
	if c, err := s.cfg.Store.CWMPCredential(ctx, d.ID); err == nil {
		user, pass = c.ConnectionRequestUsername, c.ConnectionRequestPassword
	}
	res := s.cfg.Requester.Request(ctx, d.ConnectionRequestURL, user, pass)
	out := commands.ConnectionRequest{Status: string(res.Status), HTTPStatus: res.HTTPStatus, DurationMS: res.Duration.Milliseconds(), RetryAfterMS: res.RetryAfter.Milliseconds()}
	data := map[string]any{"status": out.Status, "duration_ms": out.DurationMS}
	if res.Err != nil {
		data["error"] = res.Err.Error()
	}
	s.cfg.Bus.Publish("muster.cwmp.connection_request.completed", d.ID, data)
	return out
}

func (s *Server[C, U]) connectionRequest(w http.ResponseWriter, r *http.Request) {
	d, err := s.cfg.Store.CWMPDevice(r.Context(), r.PathValue("device_id"))
	if err != nil {
		storeError(w, r, err, "device")
		return
	}
	if d.ConnectionRequestURL == "" {
		problem(w, r, http.StatusConflict, "The device has not reported a connection request URL.")
		return
	}
	writeJSON(w, http.StatusOK, s.wake(r.Context(), d))
}

func (s *Server[C, U]) getCWMPCommand(w http.ResponseWriter, r *http.Request) {
	cmd, ok := s.cfg.Queue.Get(r.PathValue("command_id"))
	if !ok {
		problem(w, r, http.StatusNotFound, "No such command.")
		return
	}
	writeJSON(w, http.StatusOK, cmd)
}

func (s *Server[C, U]) cancelCWMPCommand(w http.ResponseWriter, r *http.Request) {
	switch err := s.cfg.Queue.Cancel(r.PathValue("command_id")); {
	case errors.Is(err, commands.ErrNotFound):
		problem(w, r, http.StatusNotFound, "No such command.")
	case errors.Is(err, commands.ErrStarted):
		problem(w, r, http.StatusConflict, "The command has started or finished.")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
