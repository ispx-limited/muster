package usp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ispx-limited/muster/usp/codec"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
	"github.com/ispx-limited/muster/usp/codec/usp_record"
)

// A transport the host runs: records to the agent land on a channel.
func TestHostTransport(t *testing.T) {
	rec := &recorder{}
	c, err := New(Config[string]{EndpointID: controllerID, Sink: rec})
	if err != nil {
		t.Fatal(err)
	}
	toAgent := make(chan []byte, 4)
	torn := make(chan struct{})
	link := c.Connect(Agent[string]{EndpointID: agentID, Transport: "mqtt", Admission: "broker"},
		func(record []byte) error { toAgent <- record; return nil },
		func() { close(torn) })

	if a, ok := c.Agent(agentID); !ok || a.Transport != "mqtt" || a.Admission != "broker" || a.Connected.IsZero() {
		t.Fatalf("agent = %+v", a)
	}

	go func() {
		_, msg, err := codec.Decode(<-toAgent)
		if err != nil {
			t.Error(err)
			return
		}
		reply, _ := codec.EncodeWrapped(&uspmsg.Msg{
			Header: &uspmsg.Header{MsgId: msg.GetHeader().GetMsgId(), MsgType: uspmsg.Header_GET_RESP},
			Body:   &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: getResp("Device.", "X", "1")}},
		}, agentID, controllerID)
		link.Receive(reply)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c.Request(ctx, agentID, getRequest("Device.")); err != nil {
		t.Fatalf("Request: %v", err)
	}

	link.Close("broker said goodbye")
	<-torn
	if _, ok := c.Agent(agentID); ok {
		t.Error("agent still listed after Close")
	}
	if d, ok := rec.find("muster.usp.agent.disconnected").(AgentDisconnected); !ok || d.Reason != "broker said goodbye" {
		t.Errorf("disconnect event = %+v", rec.find("muster.usp.agent.disconnected"))
	}
	if _, err := c.Request(ctx, agentID, getRequest("Device.")); !errors.Is(err, ErrNotConnected) {
		t.Errorf("after close: %v", err)
	}
	link.Receive([]byte("ignored once closed"))
}

func TestDisconnect(t *testing.T) {
	rec := &recorder{}
	c, _ := New(Config[string]{EndpointID: controllerID, Sink: rec})
	torn := make(chan struct{})
	c.Connect(Agent[string]{EndpointID: agentID}, func([]byte) error { return nil }, func() { close(torn) })
	c.Disconnect(agentID, "forgotten")
	<-torn
	if d, ok := rec.find("muster.usp.agent.disconnected").(AgentDisconnected); !ok || d.Reason != "forgotten" {
		t.Errorf("event = %+v", rec.find("muster.usp.agent.disconnected"))
	}
	c.Disconnect("os::nobody-1", "nothing to do")
}

func TestDisconnectRecordClosesTheLink(t *testing.T) {
	rec := &recorder{}
	c, _ := New(Config[string]{EndpointID: controllerID, Sink: rec})
	link := c.Connect(Agent[string]{EndpointID: agentID}, func([]byte) error { return nil }, nil)
	bye, _ := codec.EncodeRecord(&usp_record.Record{
		Version: "1.3", FromId: agentID, ToId: controllerID,
		RecordType: &usp_record.Record_Disconnect{Disconnect: &usp_record.DisconnectRecord{Reason: "rebooting"}},
	})
	link.Receive(bye)
	select {
	case <-link.Done():
	case <-time.After(time.Second):
		t.Fatal("link still open")
	}
	if d, ok := rec.find("muster.usp.agent.disconnected").(AgentDisconnected); !ok || d.Reason != "agent disconnected" {
		t.Errorf("event = %+v", rec.find("muster.usp.agent.disconnected"))
	}
}

func TestBusyTransportIsAnError(t *testing.T) {
	c, _ := New(Config[string]{EndpointID: controllerID})
	c.Connect(Agent[string]{EndpointID: agentID}, func([]byte) error { return ErrBusy }, nil)
	if _, err := c.Request(context.Background(), agentID, getRequest("Device.")); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v", err)
	}
}
