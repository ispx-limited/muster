// Package commands is the binary's CWMP driver: the commands the API
// accepts for a device, queued until the device is in session and then
// run in order.
//
// A CWMP device can only be sent an RPC while it is in session, so a
// command waits here until the device next connects, or until it
// expires. Commands are held in memory only; they are short-lived by
// design, and a restart loses the ones still queued.
package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/ispx-limited/muster/cwmp/rpc"
)

var (
	ErrNotFound  = errors.New("commands: no such command")
	ErrStarted   = errors.New("commands: the command has started or finished")
	ErrQueueFull = errors.New("commands: the device has as many queued commands as allowed")
)

// Status is where a command is.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Completed Status = "completed"
	Faulted   Status = "faulted"
	Expired   Status = "expired"
	Aborted   Status = "aborted"
	Cancelled Status = "cancelled"
)

// Fault is a CWMP fault as the API reports it.
type Fault struct {
	Code            int              `json:"code"`
	String          string           `json:"string"`
	ParameterFaults []ParameterFault `json:"parameter_faults,omitempty"`
}

// ParameterFault is one parameter's fault in a SetParameterValues fault.
type ParameterFault struct {
	Name   string `json:"name"`
	Code   int    `json:"code"`
	String string `json:"string"`
}

// Result is one RPC's outcome.
type Result struct {
	Method   string `json:"method"`
	Status   string `json:"status"`
	Response any    `json:"response,omitempty"`
	Fault    *Fault `json:"fault,omitempty"`
}

// ConnectionRequest is the outcome of the command's connection request.
type ConnectionRequest struct {
	Status       string `json:"status"`
	HTTPStatus   int    `json:"http_status,omitempty"`
	DurationMS   int64  `json:"duration_ms"`
	RetryAfterMS int64  `json:"retry_after_ms,omitempty"`
}

// Command is a snapshot of one command.
type Command struct {
	ID                string             `json:"id"`
	DeviceID          string             `json:"device_id"`
	Status            Status             `json:"status"`
	SessionID         string             `json:"session_id,omitempty"`
	Results           []Result           `json:"results"`
	ConnectionRequest *ConnectionRequest `json:"connection_request,omitempty"`
	CreatedAt         time.Time          `json:"created_at"`
	ExpiresAt         time.Time          `json:"expires_at"`
	FinishedAt        *time.Time         `json:"finished_at,omitempty"`
}

type command struct {
	Command
	rpcs   []rpc.Request
	hold   time.Duration
	answer time.Duration
	done   chan struct{}
}

func (c *command) finished() bool {
	switch c.Status {
	case Queued, Running:
		return false
	}
	return true
}

// Config bounds the queue.
type Config struct {
	// MaxQueued per device. Default 16.
	MaxQueued int
	// Retain is how long a finished command stays readable. Default 10m.
	Retain time.Duration
	// IdleHold is how long a session with nothing to run waits for a
	// command before it ends. Zero ends it at once.
	IdleHold time.Duration
	// MaxHold caps a command's hold and IdleHold. It must stay below
	// the engine's HoldTimeout. Default 25s.
	MaxHold time.Duration
	// Emit receives the queue's events. It must not block.
	Emit func(Event)
}

// Queue holds commands per device.
type Queue struct {
	cfg Config

	mu       sync.Mutex
	byID     map[string]*command
	byDevice map[string][]*command
	wake     map[string]chan struct{}
	stop     chan struct{}
}

// New returns a Queue and starts its expiry sweep.
func New(cfg Config) *Queue {
	if cfg.MaxQueued <= 0 {
		cfg.MaxQueued = 16
	}
	if cfg.Retain <= 0 {
		cfg.Retain = 10 * time.Minute
	}
	if cfg.MaxHold <= 0 {
		cfg.MaxHold = 25 * time.Second
	}
	if cfg.IdleHold > cfg.MaxHold {
		cfg.IdleHold = cfg.MaxHold
	}
	if cfg.Emit == nil {
		cfg.Emit = func(Event) {}
	}
	q := &Queue{
		cfg:      cfg,
		byID:     make(map[string]*command),
		byDevice: make(map[string][]*command),
		wake:     make(map[string]chan struct{}),
		stop:     make(chan struct{}),
	}
	go q.sweeper()
	return q
}

// Close stops the sweep.
func (q *Queue) Close() { close(q.stop) }

// Options shape one command.
type Options struct {
	// Hold keeps the session open this long after the command, for the
	// next one.
	Hold time.Duration
	// ExpiresIn is how long the command may stay queued.
	ExpiresIn time.Duration
	// AnswerTimeout is how long the CPE has to answer each RPC. Zero is
	// the engine's session TTL. A whole-tree read can take minutes.
	AnswerTimeout time.Duration
}

// Enqueue checks rpcs and queues them as one command for deviceID.
func (q *Queue) Enqueue(deviceID string, rpcs []RPC, hold, expiresIn time.Duration) (Command, error) {
	return q.EnqueueWith(deviceID, rpcs, Options{Hold: hold, ExpiresIn: expiresIn})
}

// EnqueueWith is Enqueue with every option.
func (q *Queue) EnqueueWith(deviceID string, rpcs []RPC, o Options) (Command, error) {
	hold, expiresIn := o.Hold, o.ExpiresIn
	reqs := make([]rpc.Request, len(rpcs))
	results := make([]Result, len(rpcs))
	for i, r := range rpcs {
		req, err := decode(r)
		if err != nil {
			return Command{}, &InvalidError{Index: i, Err: err}
		}
		reqs[i] = req
		results[i] = Result{Method: r.Method, Status: "pending"}
	}
	if hold > q.cfg.MaxHold {
		hold = q.cfg.MaxHold
	}
	now := time.Now().UTC()
	c := &command{
		Command: Command{
			ID: newID(), DeviceID: deviceID, Status: Queued, Results: results,
			CreatedAt: now, ExpiresAt: now.Add(expiresIn),
		},
		rpcs: reqs, hold: hold, answer: o.AnswerTimeout, done: make(chan struct{}),
	}

	q.mu.Lock()
	if len(q.byDevice[deviceID]) >= q.cfg.MaxQueued {
		q.mu.Unlock()
		return Command{}, ErrQueueFull
	}
	q.byID[c.ID] = c
	q.byDevice[deviceID] = append(q.byDevice[deviceID], c)
	if w := q.wake[deviceID]; w != nil {
		close(w)
		delete(q.wake, deviceID)
	}
	snap := c.snapshot()
	q.mu.Unlock()
	return snap, nil
}

// InvalidError is an RPC the API was given that cannot be sent.
type InvalidError struct {
	Index int
	Err   error
}

func (e *InvalidError) Error() string { return e.Err.Error() }

// Get returns a command.
func (q *Queue) Get(id string) (Command, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	c, ok := q.byID[id]
	if !ok {
		return Command{}, false
	}
	return c.snapshot(), true
}

// Wait returns the command when it finishes or ctx ends, whichever is
// first.
func (q *Queue) Wait(ctx context.Context, id string) (Command, bool) {
	q.mu.Lock()
	c, ok := q.byID[id]
	q.mu.Unlock()
	if !ok {
		return Command{}, false
	}
	select {
	case <-c.done:
	case <-ctx.Done():
	}
	return q.Get(id)
}

// Cancel removes a command that has not started.
func (q *Queue) Cancel(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	c, ok := q.byID[id]
	if !ok {
		return ErrNotFound
	}
	if c.Status != Queued {
		return ErrStarted
	}
	q.remove(c)
	q.finish(c, Cancelled)
	return nil
}

// SetConnectionRequest records how the command's connection request went.
func (q *Queue) SetConnectionRequest(id string, cr ConnectionRequest) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if c, ok := q.byID[id]; ok {
		c.ConnectionRequest = &cr
	}
}

// Queued is how many commands wait for deviceID.
func (q *Queue) Queued(deviceID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.byDevice[deviceID])
}

// Forget drops every queued command for deviceID, as cancelled.
func (q *Queue) Forget(deviceID string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, c := range q.byDevice[deviceID] {
		q.finish(c, Cancelled)
	}
	delete(q.byDevice, deviceID)
}

// take starts the next queued command for deviceID, or returns nil.
func (q *Queue) take(deviceID, sessionID string) *command {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.byDevice[deviceID]
	if len(list) == 0 {
		return nil
	}
	c := list[0]
	q.remove(c)
	c.Status = Running
	c.SessionID = sessionID
	return c
}

// waitFor reports whether a command arrived for deviceID within d.
func (q *Queue) waitFor(ctx context.Context, deviceID string, d time.Duration) bool {
	if d <= 0 {
		return false
	}
	q.mu.Lock()
	if len(q.byDevice[deviceID]) > 0 {
		q.mu.Unlock()
		return true
	}
	w := q.wake[deviceID]
	if w == nil {
		w = make(chan struct{})
		q.wake[deviceID] = w
	}
	q.mu.Unlock()

	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-w:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	q.mu.Lock()
	if q.wake[deviceID] == w {
		delete(q.wake, deviceID)
	}
	arrived := len(q.byDevice[deviceID]) > 0
	q.mu.Unlock()
	return arrived && ctx.Err() == nil
}

// remove takes c off its device's queue. q.mu is held.
func (q *Queue) remove(c *command) {
	list := q.byDevice[c.DeviceID]
	for i, x := range list {
		if x == c {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(q.byDevice, c.DeviceID)
	} else {
		q.byDevice[c.DeviceID] = list
	}
}

// finish marks c done. q.mu is held.
func (q *Queue) finish(c *command, s Status) {
	if c.finished() {
		return
	}
	c.Status = s
	now := time.Now().UTC()
	c.FinishedAt = &now
	for i := range c.Results {
		if c.Results[i].Status == "pending" {
			c.Results[i].Status = "not_sent"
		}
	}
	close(c.done)
}

func (q *Queue) sweeper() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-q.stop:
			return
		case now := <-t.C:
			q.sweep(now)
		}
	}
}

func (q *Queue) sweep(now time.Time) {
	var expired []Command
	q.mu.Lock()
	for id, c := range q.byID {
		switch {
		case c.Status == Queued && now.After(c.ExpiresAt):
			q.remove(c)
			q.finish(c, Expired)
			expired = append(expired, c.snapshot())
		case c.finished() && c.FinishedAt != nil && now.Sub(*c.FinishedAt) > q.cfg.Retain:
			delete(q.byID, id)
		}
	}
	q.mu.Unlock()
	for _, c := range expired {
		q.cfg.Emit(CommandExpired{Command: c})
	}
}

func (c *command) snapshot() Command {
	s := c.Command
	s.Results = append([]Result(nil), c.Results...)
	if c.ConnectionRequest != nil {
		cr := *c.ConnectionRequest
		s.ConnectionRequest = &cr
	}
	if c.FinishedAt != nil {
		f := *c.FinishedAt
		s.FinishedAt = &f
	}
	return s
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }
