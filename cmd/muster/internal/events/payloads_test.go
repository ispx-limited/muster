package events

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cmd/muster/internal/commands"
	"github.com/ispx-limited/muster/usp"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
)

func published(t *testing.T, b *Bus, s *Subscription) map[string]any {
	t.Helper()
	select {
	case e := <-s.Events():
		var data map[string]any
		if err := json.Unmarshal(mustData(t, e.JSON), &data); err != nil {
			t.Fatal(err)
		}
		return data
	case <-time.After(time.Second):
		t.Fatal("nothing published")
		return nil
	}
}

func TestNotifyPayload(t *testing.T) {
	b := NewBus("muster/x", nil)
	s := b.Subscribe(nil, "", 4)
	agent := &usp.Agent[string]{EndpointID: "os::00259E-ABC", Transport: "websocket"}
	USP(b, agent, usp.Notified{MsgID: "n-1", Notify: &uspmsg.Notify{
		SubscriptionId: "wifi",
		Notification: &uspmsg.Notify_ValueChange_{ValueChange: &uspmsg.Notify_ValueChange{
			ParamPath: "Device.WiFi.Radio.1.Channel", ParamValue: "40",
		}},
	}})
	data := published(t, b, s)
	vc, _ := data["value_change"].(map[string]any)
	if data["endpoint_id"] != "os::00259E-ABC" || data["msg_id"] != "n-1" || data["subscription_id"] != "wifi" ||
		vc["param_path"] != "Device.WiFi.Radio.1.Channel" || vc["param_value"] != "40" {
		t.Errorf("payload = %v", data)
	}
}

func TestRPCCompletedPayload(t *testing.T) {
	b := NewBus("muster/x", nil)
	s := b.Subscribe(nil, "00259E-ABC", 4)
	Commands(b, commands.RPCCompleted{CommandID: "c1", DeviceID: "00259E-ABC", SessionID: "s1", Index: 0,
		Result: commands.Result{Method: "Reboot", Status: "fault", Fault: &commands.Fault{Code: 9001, String: "denied"}}})
	data := published(t, b, s)
	fault, _ := data["fault"].(map[string]any)
	if data["command_id"] != "c1" || data["method"] != "Reboot" || data["status"] != "fault" || fault["code"] != 9001.0 {
		t.Errorf("payload = %v", data)
	}
	if _, ok := data["response"]; ok {
		t.Error("a fault carries no response")
	}
}
