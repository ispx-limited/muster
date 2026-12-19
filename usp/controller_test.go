package usp

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ispx-limited/muster/usp/codec"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
)

const (
	controllerID = "self::muster"
	agentID      = "os::00259E-ABC123"
)

type recorder struct {
	mu     sync.Mutex
	events []Event
}

func (r *recorder) Emit(_ *Agent[string], e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *recorder) find(t string) Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e.Type() == t {
			return e
		}
	}
	return nil
}

type passwords map[string]string

func (p passwords) AgentPassword(_ context.Context, eid string) (string, error) {
	if pw, ok := p[eid]; ok {
		return pw, nil
	}
	return "", ErrNoAgentCredential
}

func newController(t *testing.T) (*Controller[string], *recorder, *httptest.Server) {
	t.Helper()
	rec := &recorder{}
	c, err := New(Config[string]{
		EndpointID: controllerID,
		Auth:       BasicAuthenticator{Store: passwords{agentID: "s3cret"}},
		Sink:       rec,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(c.WebSocketHandler())
	t.Cleanup(func() { c.Close(); srv.Close() })
	return c, rec, srv
}

// agent is the agent's side of a WebSocket session.
type agent struct {
	t  *testing.T
	ws *websocket.Conn
	id string
}

func dial(t *testing.T, srv *httptest.Server, eid, password string, subprotocols ...string) (*agent, *http.Response, error) {
	t.Helper()
	if subprotocols == nil {
		subprotocols = []string{Subprotocol}
	}
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/?eid=" + url.QueryEscape(eid)
	h := http.Header{}
	h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(":"+password)))
	d := websocket.Dialer{Subprotocols: subprotocols, HandshakeTimeout: 2 * time.Second}
	ws, resp, err := d.Dial(u, h)
	if err != nil {
		return nil, resp, err
	}
	t.Cleanup(func() { ws.Close() })
	return &agent{t: t, ws: ws, id: eid}, resp, nil
}

func (a *agent) read() *uspmsg.Msg {
	a.t.Helper()
	_ = a.ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := a.ws.ReadMessage()
	if err != nil {
		a.t.Fatalf("agent read: %v", err)
	}
	rec, msg, err := codec.Decode(data)
	if err != nil {
		a.t.Fatalf("agent decode: %v", err)
	}
	if rec.GetFromId() != controllerID || rec.GetToId() != a.id {
		a.t.Fatalf("record from %q to %q", rec.GetFromId(), rec.GetToId())
	}
	return msg
}

func (a *agent) write(msg *uspmsg.Msg, from, to string) {
	a.t.Helper()
	data, err := codec.EncodeWrapped(msg, from, to)
	if err != nil {
		a.t.Fatal(err)
	}
	if err := a.ws.WriteMessage(websocket.BinaryMessage, data); err != nil {
		a.t.Fatal(err)
	}
}

func (a *agent) respond(msgID string, resp *uspmsg.Response) {
	a.write(&uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: msgID, MsgType: uspmsg.Header_GET_RESP},
		Body:   &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: resp}},
	}, a.id, controllerID)
}

func waitConnected(t *testing.T, c *Controller[string], eid string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := c.Agent(eid); ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never connected", eid)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func getRequest(path string) *uspmsg.Request {
	return &uspmsg.Request{ReqType: &uspmsg.Request_Get{Get: &uspmsg.Get{ParamPaths: []string{path}}}}
}

func getResp(path, param, value string) *uspmsg.Response {
	return &uspmsg.Response{RespType: &uspmsg.Response_GetResp{GetResp: &uspmsg.GetResp{
		ReqPathResults: []*uspmsg.GetResp_RequestedPathResult{{
			RequestedPath: path,
			ResolvedPathResults: []*uspmsg.GetResp_ResolvedPathResult{{
				ResolvedPath: path, ResultParams: map[string]string{param: value},
			}},
		}},
	}}}
}

func TestRequestAndResponse(t *testing.T) {
	c, rec, srv := newController(t)
	a, _, err := dial(t, srv, agentID, "s3cret")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	waitConnected(t, c, agentID)
	if got, _ := c.Agent(agentID); got.Admission != agentID || got.Transport != "websocket" {
		t.Errorf("agent = %+v", got)
	}

	go func() {
		msg := a.read()
		if msg.GetHeader().GetMsgType() != uspmsg.Header_GET {
			t.Errorf("msg type %v", msg.GetHeader().GetMsgType())
		}
		a.respond(msg.GetHeader().GetMsgId(), getResp("Device.WiFi.Radio.1.", "Channel", "36"))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := c.Request(ctx, agentID, getRequest("Device.WiFi.Radio.1."))
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	got := resp.GetGetResp().GetReqPathResults()[0].GetResolvedPathResults()[0].GetResultParams()["Channel"]
	if got != "36" {
		t.Errorf("Channel = %q", got)
	}
	if rec.find("muster.usp.agent.connected") == nil {
		t.Error("no connected event")
	}
}

func TestAgentError(t *testing.T) {
	c, _, srv := newController(t)
	a, _, _ := dial(t, srv, agentID, "s3cret")
	waitConnected(t, c, agentID)
	go func() {
		msg := a.read()
		a.write(&uspmsg.Msg{
			Header: &uspmsg.Header{MsgId: msg.GetHeader().GetMsgId(), MsgType: uspmsg.Header_ERROR},
			Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Error{Error: &uspmsg.Error{
				ErrCode: 7026, ErrMsg: "Invalid path",
				ParamErrs: []*uspmsg.Error_ParamError{{ParamPath: "Device.Nope.", ErrCode: 7026}},
			}}},
		}, agentID, controllerID)
	}()
	_, err := c.Request(context.Background(), agentID, getRequest("Device.Nope."))
	var e *Error
	if !errors.As(err, &e) || e.Code != 7026 || len(e.ParamErrs) != 1 {
		t.Errorf("err = %v", err)
	}
}

func TestNotifyIsReportedAndAcknowledged(t *testing.T) {
	c, rec, srv := newController(t)
	a, _, _ := dial(t, srv, agentID, "s3cret")
	waitConnected(t, c, agentID)
	a.write(&uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: "n-1", MsgType: uspmsg.Header_NOTIFY},
		Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Request{Request: &uspmsg.Request{ReqType: &uspmsg.Request_Notify{Notify: &uspmsg.Notify{
			SubscriptionId: "wifi-channel",
			SendResp:       true,
			Notification: &uspmsg.Notify_ValueChange_{ValueChange: &uspmsg.Notify_ValueChange{
				ParamPath: "Device.WiFi.Radio.1.Channel", ParamValue: "40",
			}},
		}}}}},
	}, agentID, controllerID)

	ack := a.read()
	if ack.GetHeader().GetMsgId() != "n-1" || ack.GetHeader().GetMsgType() != uspmsg.Header_NOTIFY_RESP ||
		ack.GetBody().GetResponse().GetNotifyResp().GetSubscriptionId() != "wifi-channel" {
		t.Errorf("ack = %v", ack)
	}
	n, ok := rec.find("muster.usp.notify").(Notified)
	if !ok || n.Notify.GetValueChange().GetParamValue() != "40" {
		t.Errorf("notify event = %+v", rec.find("muster.usp.notify"))
	}
}

func TestRegisterIsAccepted(t *testing.T) {
	c, _, srv := newController(t)
	a, _, _ := dial(t, srv, agentID, "s3cret")
	waitConnected(t, c, agentID)
	a.write(&uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: "r-1", MsgType: uspmsg.Header_REGISTER},
		Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Request{Request: &uspmsg.Request{ReqType: &uspmsg.Request_Register{Register: &uspmsg.Register{
			RegPaths: []*uspmsg.Register_RegistrationPath{{Path: "Device.X_EXAMPLE_App."}},
		}}}}},
	}, agentID, controllerID)
	resp := a.read()
	results := resp.GetBody().GetResponse().GetRegisterResp().GetRegisteredPathResults()
	if resp.GetHeader().GetMsgType() != uspmsg.Header_REGISTER_RESP || len(results) != 1 ||
		results[0].GetOperStatus().GetOperSuccess().GetRegisteredPath() != "Device.X_EXAMPLE_App." {
		t.Errorf("resp = %v", resp)
	}
}

func TestRecordsNotFromTheAgentAreDropped(t *testing.T) {
	c, rec, srv := newController(t)
	a, _, _ := dial(t, srv, agentID, "s3cret")
	waitConnected(t, c, agentID)

	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := c.Request(ctx, agentID, getRequest("Device."))
		done <- err
	}()
	msg := a.read()
	// A response claiming another sender, then one for another
	// controller: neither may answer the request.
	a.write(&uspmsg.Msg{Header: &uspmsg.Header{MsgId: msg.GetHeader().GetMsgId()}, Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: getResp("Device.", "X", "1")}}}, "os::OTHER-1", controllerID)
	a.write(&uspmsg.Msg{Header: &uspmsg.Header{MsgId: msg.GetHeader().GetMsgId()}, Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: getResp("Device.", "X", "1")}}}, agentID, "self::someone-else")
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the request to time out", err)
	}

	// A late answer is reported as unmatched.
	a.respond(msg.GetHeader().GetMsgId(), getResp("Device.", "X", "1"))
	deadline := time.Now().Add(2 * time.Second)
	for rec.find("muster.usp.response.unmatched") == nil {
		if time.Now().After(deadline) {
			t.Fatal("no unmatched event")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNotConnectedAndNotARequest(t *testing.T) {
	c, _, _ := newController(t)
	if _, err := c.Request(context.Background(), agentID, getRequest("Device.")); !errors.Is(err, ErrNotConnected) {
		t.Errorf("not connected: %v", err)
	}
	notify := &uspmsg.Request{ReqType: &uspmsg.Request_Notify{Notify: &uspmsg.Notify{}}}
	if _, err := c.Request(context.Background(), agentID, notify); !errors.Is(err, ErrNotARequest) {
		t.Errorf("notify: %v", err)
	}
}

func TestDisconnectFailsTheOutstandingRequest(t *testing.T) {
	c, rec, srv := newController(t)
	a, _, _ := dial(t, srv, agentID, "s3cret")
	waitConnected(t, c, agentID)
	go func() {
		a.read()
		a.ws.Close()
	}()
	if _, err := c.Request(context.Background(), agentID, getRequest("Device.")); !errors.Is(err, ErrDisconnected) {
		t.Errorf("err = %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for rec.find("muster.usp.agent.disconnected") == nil {
		if time.Now().After(deadline) {
			t.Fatal("no disconnected event")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReconnectReplacesTheOldSession(t *testing.T) {
	c, rec, srv := newController(t)
	first, _, _ := dial(t, srv, agentID, "s3cret")
	waitConnected(t, c, agentID)
	before, _ := c.Agent(agentID)

	second, _, err := dial(t, srv, agentID, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if now, _ := c.Agent(agentID); now.Connected.After(before.Connected) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second connection never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = first.ws.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := first.ws.ReadMessage(); err == nil {
		t.Error("first connection is still open")
	}
	if len(c.Agents()) != 1 || rec.find("muster.usp.agent.disconnected") != nil {
		t.Errorf("agents %d, disconnected event %v", len(c.Agents()), rec.find("muster.usp.agent.disconnected"))
	}

	go func() {
		msg := second.read()
		second.respond(msg.GetHeader().GetMsgId(), getResp("Device.", "X", "1"))
	}()
	if _, err := c.Request(context.Background(), agentID, getRequest("Device.")); err != nil {
		t.Errorf("request on the new session: %v", err)
	}
}

func TestUpgradeRefusals(t *testing.T) {
	_, rec, srv := newController(t)
	cases := []struct {
		name     string
		eid, pw  string
		protos   []string
		wantCode int
	}{
		{"no subprotocol", agentID, "s3cret", []string{"chat"}, http.StatusBadRequest},
		{"no eid", "", "s3cret", nil, http.StatusBadRequest},
		{"bad eid", "not an endpoint", "s3cret", nil, http.StatusBadRequest},
		{"wrong password", agentID, "nope", nil, http.StatusUnauthorized},
		{"unknown agent", "os::00259E-OTHER", "s3cret", nil, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		_, resp, err := dial(t, srv, tc.eid, tc.pw, tc.protos...)
		if err == nil || resp == nil || resp.StatusCode != tc.wantCode {
			code := 0
			if resp != nil {
				code = resp.StatusCode
			}
			t.Errorf("%s: err %v, status %d, want %d", tc.name, err, code, tc.wantCode)
		}
	}
	if rec.find("muster.auth.failed") == nil {
		t.Error("no auth.failed event")
	}
}

func TestSourceAddressUsesOnlyTrustedProxies(t *testing.T) {
	rec := &recorder{}
	c, _ := New(Config[string]{EndpointID: controllerID, Sink: rec, TrustedProxies: []string{"10.0.0.0/8"}})
	srv := httptest.NewServer(c.WebSocketHandler())
	defer srv.Close()
	defer c.Close()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/?eid=" + url.QueryEscape(agentID)
	h := http.Header{"X-Forwarded-For": []string{"203.0.113.9"}}
	ws, _, err := (&websocket.Dialer{Subprotocols: []string{Subprotocol}}).Dial(u, h)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got, ok := c.Agent(agentID); ok {
			if got.SourceAddress != "127.0.0.1" {
				t.Errorf("source = %q: the header came from an untrusted peer", got.SourceAddress)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNewNeedsAnEndpointID(t *testing.T) {
	if _, err := New(Config[string]{EndpointID: "muster"}); err == nil {
		t.Error("want an error for an invalid controller Endpoint ID")
	}
}
