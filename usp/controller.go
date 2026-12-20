package usp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ispx-limited/muster/internal/clientip"
	"github.com/ispx-limited/muster/usp/codec"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
	"github.com/ispx-limited/muster/usp/endpoint"
)

var (
	// ErrNotConnected means the agent has no open transport, so nothing
	// can be sent to it. USP has no queue here.
	ErrNotConnected = errors.New("usp: agent not connected")
	// ErrDisconnected means the agent's transport closed while a request
	// was outstanding.
	ErrDisconnected = errors.New("usp: agent disconnected before answering")
	// ErrNotARequest means the message is not one a controller sends.
	ErrNotARequest = errors.New("usp: not a request a controller sends")
	// ErrBusy means the agent's send buffer is full.
	ErrBusy = errors.New("usp: agent send buffer full")
)

// Error is a USP Error message from the agent.
type Error struct {
	Code      uint32
	Message   string
	ParamErrs []*uspmsg.Error_ParamError
}

func (e *Error) Error() string { return fmt.Sprintf("usp: agent error %d: %s", e.Code, e.Message) }

// Agent is a connected USP agent.
type Agent[A any] struct {
	EndpointID    string
	Transport     string
	SourceAddress string
	Connected     time.Time
	// Admission is what the AgentAuthenticator returned.
	Admission A
}

// Config configures a Controller.
type Config[A any] struct {
	// EndpointID is this controller's own Endpoint ID, such as
	// "self::muster". Required.
	EndpointID string
	// Auth authenticates agents. Nil admits every agent.
	Auth AgentAuthenticator[A]
	// Sink receives events. Nil drops them.
	Sink   Sink[A]
	Logger *slog.Logger
	// TrustedProxies are the networks whose X-Forwarded-For is believed.
	TrustedProxies []string

	// WebSocket settings. Defaults: 60s read timeout, 9s ping period,
	// 10s write wait, 1 MiB messages.
	ReadTimeout     time.Duration
	PingPeriod      time.Duration
	WriteWait       time.Duration
	MaxMessageBytes int64

	// AckNotify decides whether a Notify that asks for a response gets
	// one. Returning false leaves it unacknowledged, so the agent sends
	// it again, as a host does when it could not take the notification
	// in. Nil acknowledges every one.
	AckNotify func(a *Agent[A], n Notified) bool

	// Each of these is off by default, and is how Herder behaves.

	// AcceptAnyToID handles a Record whatever its to_id. By default one
	// addressed to anyone but this controller is dropped.
	AcceptAnyToID bool
	// KeepOpenOnDisconnect leaves the transport open when the agent sends
	// a Disconnect record, reporting it only. By default the Link closes.
	KeepOpenOnDisconnect bool
	// AnswerOnAnyLink matches a response to its request by msg_id alone,
	// whichever of the agent's connections it arrives on, and keeps a
	// request waiting when the connection it went out on closes. By
	// default only that connection may answer, and its closing fails the
	// request.
	AnswerOnAnyLink bool
	// QuietRefusals answers an agent whose credential is wrong, or cannot
	// be read, with a 401 and no challenge. By default a wrong credential
	// is challenged and an unreadable one is a 503.
	QuietRefusals bool
}

// Controller is a USP controller: agents connect to it, it sends them
// requests and receives their notifications.
type Controller[A any] struct {
	cfg     Config[A]
	proxies *clientip.Resolver

	mu      sync.Mutex
	agents  map[string]*Link[A]
	pending map[string]*waiter
}

type waiter struct {
	endpointID string
	conn       any
	reply      chan *uspmsg.Msg
}

// New returns a Controller.
func New[A any](cfg Config[A]) (*Controller[A], error) {
	if err := endpoint.Validate(cfg.EndpointID); err != nil {
		return nil, fmt.Errorf("usp: controller endpoint ID: %w", err)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 60 * time.Second
	}
	if cfg.PingPeriod <= 0 {
		cfg.PingPeriod = 9 * time.Second
	}
	if cfg.WriteWait <= 0 {
		cfg.WriteWait = 10 * time.Second
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = 1 << 20
	}
	return &Controller[A]{
		cfg:     cfg,
		proxies: clientip.New(cfg.TrustedProxies),
		agents:  make(map[string]*Link[A]),
		pending: make(map[string]*waiter),
	}, nil
}

// EndpointID is the controller's own Endpoint ID.
func (c *Controller[A]) EndpointID() string { return c.cfg.EndpointID }

// Agent returns the connected agent with this Endpoint ID.
func (c *Controller[A]) Agent(endpointID string) (Agent[A], bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a, ok := c.agents[endpointID]; ok {
		return a.agent, true
	}
	return Agent[A]{}, false
}

// Agents returns every connected agent.
func (c *Controller[A]) Agents() []Agent[A] {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Agent[A], 0, len(c.agents))
	for _, a := range c.agents {
		out = append(out, a.agent)
	}
	return out
}

// Disconnect closes the agent's current transport, if it has one.
func (c *Controller[A]) Disconnect(endpointID, reason string) {
	c.mu.Lock()
	a := c.agents[endpointID]
	c.mu.Unlock()
	if a != nil {
		a.Close(reason)
	}
}

// Close disconnects every agent.
func (c *Controller[A]) Close() {
	c.mu.Lock()
	conns := make([]*Link[A], 0, len(c.agents))
	for _, a := range c.agents {
		conns = append(conns, a)
	}
	c.mu.Unlock()
	for _, a := range conns {
		a.Close("controller closed")
	}
}

// Request sends req to the agent and returns its response. An Error
// message from the agent is returned as *Error.
func (c *Controller[A]) Request(ctx context.Context, endpointID string, req *uspmsg.Request) (*uspmsg.Response, error) {
	return c.RequestID(ctx, endpointID, newMsgID(), req)
}

// RequestID is Request with the msg_id chosen by the caller.
func (c *Controller[A]) RequestID(ctx context.Context, endpointID, msgID string, req *uspmsg.Request) (*uspmsg.Response, error) {
	a, record, err := c.prepare(endpointID, msgID, req)
	if err != nil {
		return nil, err
	}

	w := &waiter{endpointID: endpointID, conn: a, reply: make(chan *uspmsg.Msg, 1)}
	c.mu.Lock()
	c.pending[msgID] = w
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, msgID)
		c.mu.Unlock()
	}()

	if err := a.deliver(record); err != nil {
		return nil, err
	}

	closed := a.closed
	if c.cfg.AnswerOnAnyLink {
		closed = nil
	}
	select {
	case resp := <-w.reply:
		if resp == nil {
			return nil, ErrDisconnected
		}
		if e := resp.GetBody().GetError(); e != nil {
			return nil, &Error{Code: e.GetErrCode(), Message: e.GetErrMsg(), ParamErrs: e.GetParamErrs()}
		}
		return resp.GetBody().GetResponse(), nil
	case <-closed:
		return nil, ErrDisconnected
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Send sends req under msgID and does not wait. Its response arrives as
// a ResponseUnmatched event carrying the message, for a host that
// matches responses to requests itself, across processes.
func (c *Controller[A]) Send(endpointID, msgID string, req *uspmsg.Request) error {
	a, record, err := c.prepare(endpointID, msgID, req)
	if err != nil {
		return err
	}
	return a.deliver(record)
}

// prepare finds the agent's Link and encodes req for it.
func (c *Controller[A]) prepare(endpointID, msgID string, req *uspmsg.Request) (*Link[A], []byte, error) {
	msgType, err := requestType(req)
	if err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	a := c.agents[endpointID]
	c.mu.Unlock()
	if a == nil {
		return nil, nil, ErrNotConnected
	}
	msg := &uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: msgID, MsgType: msgType},
		Body:   &uspmsg.Body{MsgBody: &uspmsg.Body_Request{Request: req}},
	}
	record, err := codec.EncodeWrapped(msg, c.cfg.EndpointID, endpointID)
	if err != nil {
		return nil, nil, err
	}
	return a, record, nil
}

// requestType is the header type for a request a controller may send.
func requestType(req *uspmsg.Request) (uspmsg.Header_MsgType, error) {
	switch req.GetReqType().(type) {
	case *uspmsg.Request_Get:
		return uspmsg.Header_GET, nil
	case *uspmsg.Request_GetSupportedDm:
		return uspmsg.Header_GET_SUPPORTED_DM, nil
	case *uspmsg.Request_GetInstances:
		return uspmsg.Header_GET_INSTANCES, nil
	case *uspmsg.Request_Set:
		return uspmsg.Header_SET, nil
	case *uspmsg.Request_Add:
		return uspmsg.Header_ADD, nil
	case *uspmsg.Request_Delete:
		return uspmsg.Header_DELETE, nil
	case *uspmsg.Request_Operate:
		return uspmsg.Header_OPERATE, nil
	case *uspmsg.Request_GetSupportedProtocol:
		return uspmsg.Header_GET_SUPPORTED_PROTO, nil
	default:
		return 0, ErrNotARequest
	}
}

// receive handles one Record from a connected agent.
func (c *Controller[A]) receive(a *Link[A], data []byte) {
	rec, err := codec.DecodeRecord(data)
	if err != nil {
		c.cfg.Logger.Warn("usp: undecodable record", "endpoint_id", a.agent.EndpointID, "err", err)
		return
	}
	// The transport authenticated the agent; a Record claiming to be
	// from anyone else, or for anyone but this controller, is dropped
	// before anything reads it.
	if rec.GetFromId() != a.agent.EndpointID {
		c.cfg.Logger.Warn("usp: record from_id does not match the connection", "endpoint_id", a.agent.EndpointID, "from_id", rec.GetFromId())
		return
	}
	if rec.GetToId() != c.cfg.EndpointID && !c.cfg.AcceptAnyToID {
		c.cfg.Logger.Warn("usp: record addressed to another endpoint", "endpoint_id", a.agent.EndpointID, "to_id", rec.GetToId())
		return
	}
	// An agent going away on purpose says so (TR-369 R-MTP.5).
	if rec.GetDisconnect() != nil {
		if c.cfg.KeepOpenOnDisconnect {
			c.emit(a, AgentDisconnected{Reason: "agent sent a Disconnect record"})
			return
		}
		a.Close("agent disconnected")
		return
	}
	msg, err := codec.DecodeMessage(rec)
	if err != nil {
		// Connect and disconnect records carry no message.
		if !errors.Is(err, codec.ErrUnsupportedRecordType) {
			c.cfg.Logger.Warn("usp: undecodable message", "endpoint_id", a.agent.EndpointID, "err", err)
		}
		return
	}

	body := msg.GetBody()
	switch {
	case body.GetResponse() != nil || body.GetError() != nil:
		c.deliver(a, msg)
	case body.GetRequest().GetNotify() != nil:
		n := body.GetRequest().GetNotify()
		ev := Notified{MsgID: msg.GetHeader().GetMsgId(), Notify: n}
		c.emit(a, ev)
		if n.GetSendResp() && (c.cfg.AckNotify == nil || c.cfg.AckNotify(&a.agent, ev)) {
			c.reply(a, msg.GetHeader().GetMsgId(), uspmsg.Header_NOTIFY_RESP, &uspmsg.Response{
				RespType: &uspmsg.Response_NotifyResp{NotifyResp: &uspmsg.NotifyResp{SubscriptionId: n.GetSubscriptionId()}},
			})
		}
	case body.GetRequest().GetRegister() != nil:
		c.reply(a, msg.GetHeader().GetMsgId(), uspmsg.Header_REGISTER_RESP, registerResp(body.GetRequest().GetRegister()))
	case body.GetRequest().GetDeregister() != nil:
		c.reply(a, msg.GetHeader().GetMsgId(), uspmsg.Header_DEREGISTER_RESP, deregisterResp(body.GetRequest().GetDeregister()))
	default:
		c.cfg.Logger.Info("usp: unhandled message", "endpoint_id", a.agent.EndpointID, "msg_type", msg.GetHeader().GetMsgType().String())
	}
}

func (c *Controller[A]) deliver(a *Link[A], msg *uspmsg.Msg) {
	id := msg.GetHeader().GetMsgId()
	c.mu.Lock()
	w := c.pending[id]
	if w != nil && w.conn != any(a) && !c.cfg.AnswerOnAnyLink {
		// Only the connection a request went out on may answer it.
		w = nil
	}
	if w != nil {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if w == nil {
		c.emit(a, ResponseUnmatched{MsgID: id, MsgType: msg.GetHeader().GetMsgType().String(), Msg: msg})
		return
	}
	w.reply <- msg
}

func (c *Controller[A]) reply(a *Link[A], msgID string, t uspmsg.Header_MsgType, resp *uspmsg.Response) {
	msg := &uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: msgID, MsgType: t},
		Body:   &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: resp}},
	}
	record, err := codec.EncodeWrapped(msg, c.cfg.EndpointID, a.agent.EndpointID)
	if err != nil {
		c.cfg.Logger.Error("usp: encode reply", "err", err)
		return
	}
	if err := a.deliver(record); err != nil {
		c.cfg.Logger.Warn("usp: reply not sent", "endpoint_id", a.agent.EndpointID, "msg_type", t.String(), "err", err)
	}
}

// register adds a connection, replacing any earlier one for the same
// agent: TR-369 R-WS.4 allows one open session between two endpoints.
func (c *Controller[A]) register(a *Link[A]) {
	c.mu.Lock()
	old := c.agents[a.agent.EndpointID]
	c.agents[a.agent.EndpointID] = a
	c.mu.Unlock()
	if old != nil {
		old.shut()
	}
	c.emit(a, AgentConnected{})
}

// unregister removes a connection if it is still the current one.
func (c *Controller[A]) unregister(a *Link[A], reason string) {
	c.mu.Lock()
	current := c.agents[a.agent.EndpointID] == a
	if current {
		delete(c.agents, a.agent.EndpointID)
	}
	c.mu.Unlock()
	if current {
		c.emit(a, AgentDisconnected{Reason: reason})
	}
}

func (c *Controller[A]) emit(a *Link[A], e Event) {
	if c.cfg.Sink != nil {
		agent := a.agent
		c.cfg.Sink.Emit(&agent, e)
	}
}

func registerResp(reg *uspmsg.Register) *uspmsg.Response {
	results := make([]*uspmsg.RegisterResp_RegisteredPathResult, 0, len(reg.GetRegPaths()))
	for _, rp := range reg.GetRegPaths() {
		results = append(results, &uspmsg.RegisterResp_RegisteredPathResult{
			RequestedPath: rp.GetPath(),
			OperStatus: &uspmsg.RegisterResp_RegisteredPathResult_OperationStatus{
				OperStatus: &uspmsg.RegisterResp_RegisteredPathResult_OperationStatus_OperSuccess{
					OperSuccess: &uspmsg.RegisterResp_RegisteredPathResult_OperationStatus_OperationSuccess{RegisteredPath: rp.GetPath()},
				},
			},
		})
	}
	return &uspmsg.Response{RespType: &uspmsg.Response_RegisterResp{RegisterResp: &uspmsg.RegisterResp{RegisteredPathResults: results}}}
}

func deregisterResp(dereg *uspmsg.Deregister) *uspmsg.Response {
	results := make([]*uspmsg.DeregisterResp_DeregisteredPathResult, 0, len(dereg.GetPaths()))
	for _, p := range dereg.GetPaths() {
		results = append(results, &uspmsg.DeregisterResp_DeregisteredPathResult{
			RequestedPath: p,
			OperStatus: &uspmsg.DeregisterResp_DeregisteredPathResult_OperationStatus{
				OperStatus: &uspmsg.DeregisterResp_DeregisteredPathResult_OperationStatus_OperSuccess{
					OperSuccess: &uspmsg.DeregisterResp_DeregisteredPathResult_OperationStatus_OperationSuccess{DeregisteredPath: []string{p}},
				},
			},
		})
	}
	return &uspmsg.Response{RespType: &uspmsg.Response_DeregisterResp{DeregisterResp: &uspmsg.DeregisterResp{DeregisteredPathResults: results}}}
}

func newMsgID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
