package mqtt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"

	"github.com/ispx-limited/muster/usp"
	"github.com/ispx-limited/muster/usp/codec"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
	"github.com/ispx-limited/muster/usp/codec/usp_record"
)

const (
	controllerID = "self::muster"
	agentID      = "os::00259E-ABC123"
)

// broker is a NATS server with its MQTT listener, as Herder's stack runs.
func broker(t *testing.T) string {
	t.Helper()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	opts := &natsserver.Options{
		Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		ServerName: "mqtt-test", JetStream: true, StoreDir: t.TempDir(),
	}
	opts.MQTT.Host = "127.0.0.1"
	opts.MQTT.Port = port
	s, err := natsserver.NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	t.Cleanup(s.Shutdown)
	if !s.ReadyForConnections(5 * time.Second) {
		t.Fatal("broker not ready")
	}
	return fmt.Sprintf("mqtt://127.0.0.1:%d", port)
}

type events struct {
	mu  sync.Mutex
	all []usp.Event
}

func (e *events) Emit(_ *usp.Agent[string], ev usp.Event) {
	e.mu.Lock()
	e.all = append(e.all, ev)
	e.mu.Unlock()
}

func (e *events) has(t string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.all {
		if ev.Type() == t {
			return true
		}
	}
	return false
}

// agent is a USP agent's MQTT side, using the topics the CPE simulator
// uses: it publishes to its slot under the controller topic with its
// inbox as reply-to, and reads its inbox.
type agent struct {
	t      *testing.T
	client paho.Client
	inbox  chan paho.Message
	id     string
}

func newAgent(t *testing.T, url, id string) *agent {
	t.Helper()
	a := &agent{t: t, id: id, inbox: make(chan paho.Message, 8)}
	opts := paho.NewClientOptions().AddBroker(strings.Replace(url, "mqtt://", "tcp://", 1)).
		SetClientID("agent-" + strings.NewReplacer(":", "", "-", "").Replace(id)).SetProtocolVersion(4)
	a.client = paho.NewClient(opts)
	if tok := a.client.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("agent connect: %v", tok.Error())
	}
	if tok := a.client.Subscribe("usp/v1/agent/"+id+"/#", 1, func(_ paho.Client, m paho.Message) { a.inbox <- m }); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("agent subscribe: %v", tok.Error())
	}
	t.Cleanup(func() { a.client.Disconnect(100) })
	return a
}

func (a *agent) send(rec []byte, claimedSlot string) {
	a.t.Helper()
	topic := "usp/v1/controller/" + claimedSlot + "/reply-to=" + strings.ReplaceAll("usp/v1/agent/"+a.id, "/", "%2F")
	if tok := a.client.Publish(topic, 1, false, rec); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		a.t.Fatalf("agent publish: %v", tok.Error())
	}
}

func (a *agent) msg(m *uspmsg.Msg, from string) []byte {
	rec, err := codec.EncodeWrapped(m, from, controllerID)
	if err != nil {
		a.t.Fatal(err)
	}
	return rec
}

func (a *agent) read() (string, *uspmsg.Msg) {
	a.t.Helper()
	select {
	case m := <-a.inbox:
		_, msg, err := codec.Decode(m.Payload())
		if err != nil {
			a.t.Fatal(err)
		}
		return m.Topic(), msg
	case <-time.After(5 * time.Second):
		a.t.Fatal("agent received nothing")
		return "", nil
	}
}

func setup(t *testing.T) (*usp.Controller[string], *events, *agent) {
	url := broker(t)
	ev := &events{}
	c, err := usp.New(usp.Config[string]{EndpointID: controllerID, Sink: ev})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := Start(Config{URL: url, ClientID: "muster-test", ControllerTopic: "usp/v1/controller", AgentTopic: "usp/v1/agent/{endpoint_id}"}, c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tr.Close)
	return c, ev, newAgent(t, url, agentID)
}

func notify(id string) *uspmsg.Msg {
	return &uspmsg.Msg{
		Header: &uspmsg.Header{MsgId: id, MsgType: uspmsg.Header_NOTIFY},
		Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Request{Request: &uspmsg.Request{ReqType: &uspmsg.Request_Notify{Notify: &uspmsg.Notify{
			SubscriptionId: "boot", SendResp: true,
			Notification: &uspmsg.Notify_Event_{Event: &uspmsg.Notify_Event{ObjPath: "Device.", EventName: "Boot!"}},
		}}}}},
	}
}

func TestNotifyRequestAndResponse(t *testing.T) {
	c, ev, a := setup(t)

	a.send(a.msg(notify("n-1"), agentID), agentID)
	topic, ack := a.read()
	if ack.GetHeader().GetMsgType() != uspmsg.Header_NOTIFY_RESP || ack.GetHeader().GetMsgId() != "n-1" {
		t.Errorf("ack = %v", ack)
	}
	// The answer goes to the agent's reply-to, with the controller's own.
	if want := "usp/v1/agent/" + agentID + "/reply-to=usp%2Fv1%2Fcontroller%2F" + agentID; topic != want {
		t.Errorf("topic = %q, want %q", topic, want)
	}
	if got, ok := c.Agent(agentID); !ok || got.Transport != "mqtt" || !ev.has("muster.usp.notify") {
		t.Fatalf("agent %+v, events %v", got, ev.all)
	}

	go func() {
		_, req := a.read()
		a.send(a.msg(&uspmsg.Msg{
			Header: &uspmsg.Header{MsgId: req.GetHeader().GetMsgId(), MsgType: uspmsg.Header_GET_RESP},
			Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: &uspmsg.Response{RespType: &uspmsg.Response_GetResp{GetResp: &uspmsg.GetResp{
				ReqPathResults: []*uspmsg.GetResp_RequestedPathResult{{RequestedPath: "Device.DeviceInfo.SoftwareVersion"}},
			}}}}},
		}, agentID), agentID)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := c.Request(ctx, agentID, &uspmsg.Request{ReqType: &uspmsg.Request_Get{Get: &uspmsg.Get{ParamPaths: []string{"Device.DeviceInfo.SoftwareVersion"}}}})
	if err != nil || resp.GetGetResp() == nil {
		t.Fatalf("Request: %v %v", resp, err)
	}
}

func TestASlotCannotSpeakForAnotherAgent(t *testing.T) {
	c, ev, a := setup(t)
	// Published in this agent's slot, claiming to be someone else.
	a.send(a.msg(notify("n-2"), "os::00259E-OTHER"), agentID)
	time.Sleep(300 * time.Millisecond)
	if ev.has("muster.usp.notify") {
		t.Error("a record from another endpoint was accepted")
	}
	if _, ok := c.Agent("os::00259E-OTHER"); ok {
		t.Error("the claimed endpoint was admitted")
	}
}

func TestDisconnectRecordEndsTheLink(t *testing.T) {
	c, ev, a := setup(t)
	a.send(a.msg(notify("n-3"), agentID), agentID)
	a.read()
	bye, _ := codec.EncodeRecord(&usp_record.Record{Version: "1.3", FromId: agentID, ToId: controllerID,
		RecordType: &usp_record.Record_Disconnect{Disconnect: &usp_record.DisconnectRecord{Reason: "bye"}}})
	a.send(bye, agentID)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := c.Agent(agentID); !ok && ev.has("muster.usp.agent.disconnected") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("agent still connected")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, err := c.Request(context.Background(), agentID, &uspmsg.Request{ReqType: &uspmsg.Request_Get{Get: &uspmsg.Get{}}})
	if !errors.Is(err, usp.ErrNotConnected) {
		t.Errorf("after disconnect: %v", err)
	}
	// Heard from again, it is linked again.
	a.send(a.msg(notify("n-4"), agentID), agentID)
	a.read()
	if _, ok := c.Agent(agentID); !ok {
		t.Error("not linked again")
	}
}

func TestParse(t *testing.T) {
	tr := &Transport[string]{cfg: Config{ControllerTopic: "usp/v1/controller/"}}
	cases := []struct {
		topic, eid, reply string
		ok                bool
	}{
		{"usp/v1/controller/os::00259E-A", "os::00259E-A", "", true},
		{"usp/v1/controller/os::00259E-A/reply-to=usp%2Fv1%2Fagent%2Fos::00259E-A", "os::00259E-A", "usp/v1/agent/os::00259E-A", true},
		{"usp/v1/controller/not-an-endpoint", "", "", false},
		{"other/os::00259E-A", "", "", false},
	}
	for _, tc := range cases {
		eid, reply, ok := tr.parse(tc.topic)
		if eid != tc.eid || reply != tc.reply || ok != tc.ok {
			t.Errorf("%s: %q %q %v", tc.topic, eid, reply, ok)
		}
	}
}
