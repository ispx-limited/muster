package usp

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ispx-limited/muster/usp/codec"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
	"github.com/ispx-limited/muster/usp/codec/usp_record"
)

// What an agent sees, as Herder answers. See context/parity-with-herder.md.

type failingStore struct{}

func (failingStore) AgentPassword(context.Context, string) (string, error) {
	return "", errors.New("store away")
}

func upgrade(t *testing.T, srv *httptest.Server, rawQuery, password string, withAuth bool) *http.Response {
	t.Helper()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/?" + rawQuery
	h := http.Header{}
	if withAuth {
		h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(":"+password)))
	}
	_, resp, _ := (&websocket.Dialer{Subprotocols: []string{Subprotocol}}).Dial(u, h)
	if resp == nil {
		t.Fatal("no response")
	}
	return resp
}

func body(resp *http.Response) string {
	b := new(strings.Builder)
	buf := make([]byte, 512)
	n, _ := resp.Body.Read(buf)
	b.Write(buf[:n])
	return strings.TrimSpace(b.String())
}

func TestUpgradeRefusalsAsHerder(t *testing.T) {
	_, _, srv := newController(t)
	eid := "eid=" + url.QueryEscape(agentID)
	cases := []struct {
		name, query, pw string
		auth            bool
		code            int
		text            string
		challenge       bool
	}{
		{"no eid", "", "s3cret", true, 400, "?eid= is required", false},
		{"bad eid", "eid=nope", "s3cret", true, 400, "eid is not TR-369 §2.2 endpoint-id shaped", false},
		{"no credential", eid, "", false, 401, "Authorization: Basic required", true},
		{"wrong credential", eid, "wrong", true, 401, "authentication failed", true},
	}
	for _, tc := range cases {
		resp := upgrade(t, srv, tc.query, tc.pw, tc.auth)
		if resp.StatusCode != tc.code || body(resp) != tc.text || (resp.Header.Get("WWW-Authenticate") != "") != tc.challenge {
			t.Errorf("%s: %d %q challenge=%q", tc.name, resp.StatusCode, body(resp), resp.Header.Get("WWW-Authenticate"))
		}
	}
}

func TestQuietRefusals(t *testing.T) {
	for _, tc := range []struct {
		store AgentCredentialStore
		quiet bool
		code  int
	}{
		{passwords{agentID: "s3cret"}, true, 401},
		{failingStore{}, true, 401},
		{failingStore{}, false, 503},
	} {
		c, _ := New(Config[string]{EndpointID: controllerID, Auth: BasicAuthenticator{Store: tc.store}, QuietRefusals: tc.quiet})
		srv := httptest.NewServer(c.WebSocketHandler())
		resp := upgrade(t, srv, "eid="+url.QueryEscape(agentID), "wrong", true)
		if resp.StatusCode != tc.code || (tc.quiet && resp.Header.Get("WWW-Authenticate") != "") {
			t.Errorf("quiet=%v %T: %d %q", tc.quiet, tc.store, resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
		}
		srv.Close()
		c.Close()
	}
}

func hostLink(t *testing.T, cfg Config[string]) (*Controller[string], *recorder, *Link[string], chan []byte) {
	t.Helper()
	rec := &recorder{}
	cfg.EndpointID, cfg.Sink = controllerID, rec
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan []byte, 8)
	l := c.Connect(Agent[string]{EndpointID: agentID}, func(r []byte) error { out <- r; return nil }, nil)
	return c, rec, l, out
}

func notifyRecord(t *testing.T, to string) []byte {
	t.Helper()
	rec, err := codec.EncodeWrapped(&uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: "n-1", MsgType: uspmsg.Header_NOTIFY},
		Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Request{Request: &uspmsg.Request{ReqType: &uspmsg.Request_Notify{Notify: &uspmsg.Notify{
			SubscriptionId: "s", SendResp: true,
			Notification: &uspmsg.Notify_Event_{Event: &uspmsg.Notify_Event{ObjPath: "Device.", EventName: "Boot!"}},
		}}}}},
	}, agentID, to)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestAcceptAnyToID(t *testing.T) {
	_, strict, l, _ := hostLink(t, Config[string]{})
	l.Receive(notifyRecord(t, "self::someone-else"))
	if strict.find("muster.usp.notify") != nil {
		t.Error("default handled a record for another controller")
	}
	_, open, l2, _ := hostLink(t, Config[string]{AcceptAnyToID: true})
	l2.Receive(notifyRecord(t, "self::someone-else"))
	if open.find("muster.usp.notify") == nil {
		t.Error("AcceptAnyToID dropped it")
	}
}

func TestKeepOpenOnDisconnect(t *testing.T) {
	c, rec, l, _ := hostLink(t, Config[string]{KeepOpenOnDisconnect: true})
	bye, _ := codec.EncodeRecord(&usp_record.Record{Version: "1.3", FromId: agentID, ToId: controllerID,
		RecordType: &usp_record.Record_Disconnect{Disconnect: &usp_record.DisconnectRecord{}}})
	l.Receive(bye)
	if _, ok := c.Agent(agentID); !ok {
		t.Error("the Link closed")
	}
	if rec.find("muster.usp.agent.disconnected") == nil {
		t.Error("the Disconnect was not reported")
	}
}

func TestAckNotify(t *testing.T) {
	_, _, l, out := hostLink(t, Config[string]{AckNotify: func(*Agent[string], Notified) bool { return false }})
	l.Receive(notifyRecord(t, controllerID))
	select {
	case <-out:
		t.Error("a NotifyResp went out")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAnswerOnAnyLinkAndRequestID(t *testing.T) {
	c, _, first, out := hostLink(t, Config[string]{AnswerOnAnyLink: true})
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := c.RequestID(ctx, agentID, "herder-task-7", getRequest("Device."))
		done <- err
	}()
	_, msg, _ := codec.Decode(<-out)
	if msg.GetHeader().GetMsgId() != "herder-task-7" {
		t.Errorf("msg_id = %q", msg.GetHeader().GetMsgId())
	}
	// The agent reconnects before it answers.
	first.Close("reconnecting")
	second := c.Connect(Agent[string]{EndpointID: agentID}, func([]byte) error { return nil }, nil)
	reply, _ := codec.EncodeWrapped(&uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: "herder-task-7", MsgType: uspmsg.Header_GET_RESP},
		Body:   &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: getResp("Device.", "X", "1")}},
	}, agentID, controllerID)
	second.Receive(reply)
	if err := <-done; err != nil {
		t.Errorf("answer on the new connection: %v", err)
	}
}

func TestSendLeavesTheResponseToTheHost(t *testing.T) {
	c, rec, l, out := hostLink(t, Config[string]{})
	if err := c.Send(agentID, "task-9", getRequest("Device.")); err != nil {
		t.Fatal(err)
	}
	<-out
	reply, _ := codec.EncodeWrapped(&uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: "task-9", MsgType: uspmsg.Header_GET_RESP},
		Body:   &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: getResp("Device.", "X", "1")}},
	}, agentID, controllerID)
	l.Receive(reply)
	u, ok := rec.find("muster.usp.response.unmatched").(ResponseUnmatched)
	if !ok || u.MsgID != "task-9" || u.Msg.GetBody().GetResponse().GetGetResp() == nil {
		t.Errorf("event = %+v", rec.find("muster.usp.response.unmatched"))
	}
}
