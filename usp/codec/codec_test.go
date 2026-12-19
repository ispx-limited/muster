package codec

import (
	"errors"
	"testing"

	"github.com/ispx-limited/muster/usp/codec/usp"
	"github.com/ispx-limited/muster/usp/codec/usp_record"
)

const (
	testAgentID      = "os::AABBCCDDEEFF"
	testControllerID = "self::controller-01"
)

// roundtrip wraps + encodes + decodes a Msg and returns the
// recovered Msg + Record. Test helper.
func roundtrip(t *testing.T, m *usp.Msg) (*usp_record.Record, *usp.Msg) {
	t.Helper()
	envelope, err := EncodeWrapped(m, testAgentID, testControllerID)
	if err != nil {
		t.Fatalf("EncodeWrapped: %v", err)
	}
	rec, msg, err := Decode(envelope)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if rec.GetFromId() != testAgentID || rec.GetToId() != testControllerID {
		t.Errorf("envelope ID round-trip mismatch: from=%q to=%q", rec.GetFromId(), rec.GetToId())
	}
	return rec, msg
}

func TestRoundTrip_Notify(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{
			MsgId:   "msg-001",
			MsgType: usp.Header_NOTIFY,
		},
		Body: &usp.Body{
			MsgBody: &usp.Body_Request{
				Request: &usp.Request{
					ReqType: &usp.Request_Notify{
						Notify: &usp.Notify{
							SubscriptionId: "sub-1",
							SendResp:       true,
							Notification: &usp.Notify_Event_{
								Event: &usp.Notify_Event{
									ObjPath:   "Device.LocalAgent.Subscription.1.",
									EventName: "Boot!",
								},
							},
						},
					},
				},
			},
		},
	}

	_, recovered := roundtrip(t, original)
	if recovered.GetHeader().GetMsgId() != "msg-001" {
		t.Errorf("msg_id mismatch: got %q", recovered.GetHeader().GetMsgId())
	}
	if recovered.GetHeader().GetMsgType() != usp.Header_NOTIFY {
		t.Errorf("msg_type mismatch: got %v", recovered.GetHeader().GetMsgType())
	}
	notify := recovered.GetBody().GetRequest().GetNotify()
	if notify == nil {
		t.Fatalf("notify request not present after round-trip")
	}
	if notify.GetSubscriptionId() != "sub-1" {
		t.Errorf("subscription_id: got %q", notify.GetSubscriptionId())
	}
	if !notify.GetSendResp() {
		t.Errorf("send_resp lost in round-trip")
	}
	if ev := notify.GetEvent(); ev == nil || ev.GetEventName() != "Boot!" {
		t.Errorf("notification event lost in round-trip: %+v", ev)
	}
}

func TestRoundTrip_Get(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-002", MsgType: usp.Header_GET},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_Get{Get: &usp.Get{
				ParamPaths: []string{"Device.DeviceInfo.SerialNumber", "Device.DeviceInfo.SoftwareVersion"},
				MaxDepth:   0,
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	get := msg.GetBody().GetRequest().GetGet()
	if get == nil {
		t.Fatalf("get request not present after round-trip")
	}
	if len(get.GetParamPaths()) != 2 {
		t.Errorf("param_paths length: got %d, want 2", len(get.GetParamPaths()))
	}
}

func TestRoundTrip_Set(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-003", MsgType: usp.Header_SET},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_Set{Set: &usp.Set{
				AllowPartial: false,
				UpdateObjs: []*usp.Set_UpdateObject{
					{
						ObjPath: "Device.WiFi.SSID.1.",
						ParamSettings: []*usp.Set_UpdateParamSetting{
							{Param: "SSID", Value: "MyNetwork", Required: true},
						},
					},
				},
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	set := msg.GetBody().GetRequest().GetSet()
	if set == nil || len(set.GetUpdateObjs()) != 1 {
		t.Fatalf("set request lost in round-trip: %+v", set)
	}
}

func TestRoundTrip_Add(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-004", MsgType: usp.Header_ADD},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_Add{Add: &usp.Add{
				AllowPartial: false,
				CreateObjs: []*usp.Add_CreateObject{
					{ObjPath: "Device.WiFi.SSID."},
				},
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	if msg.GetBody().GetRequest().GetAdd() == nil {
		t.Fatalf("add request lost")
	}
}

func TestRoundTrip_Delete(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-005", MsgType: usp.Header_DELETE},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_Delete{Delete: &usp.Delete{
				AllowPartial: false,
				ObjPaths:     []string{"Device.WiFi.SSID.1."},
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	if msg.GetBody().GetRequest().GetDelete() == nil {
		t.Fatalf("delete request lost")
	}
}

func TestRoundTrip_Operate(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-006", MsgType: usp.Header_OPERATE},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_Operate{Operate: &usp.Operate{
				Command:    "Device.Reboot()",
				CommandKey: "key-1",
				SendResp:   true,
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	op := msg.GetBody().GetRequest().GetOperate()
	if op == nil || op.GetCommand() != "Device.Reboot()" {
		t.Fatalf("operate lost in round-trip: %+v", op)
	}
}

func TestRoundTrip_GetSupportedDM(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-007", MsgType: usp.Header_GET_SUPPORTED_DM},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_GetSupportedDm{GetSupportedDm: &usp.GetSupportedDM{
				ObjPaths:            []string{"Device."},
				FirstLevelOnly:      false,
				ReturnCommands:      true,
				ReturnEvents:        true,
				ReturnParams:        true,
				ReturnUniqueKeySets: true,
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	if msg.GetBody().GetRequest().GetGetSupportedDm() == nil {
		t.Fatalf("get_supported_dm lost in round-trip")
	}
}

func TestRoundTrip_Response(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-002", MsgType: usp.Header_GET_RESP},
		Body: &usp.Body{MsgBody: &usp.Body_Response{Response: &usp.Response{
			RespType: &usp.Response_GetResp{GetResp: &usp.GetResp{
				ReqPathResults: []*usp.GetResp_RequestedPathResult{
					{RequestedPath: "Device.DeviceInfo.SerialNumber"},
				},
			}},
		}}},
	}
	_, msg := roundtrip(t, original)
	resp := msg.GetBody().GetResponse().GetGetResp()
	if resp == nil || len(resp.GetReqPathResults()) != 1 {
		t.Fatalf("get_resp lost in round-trip: %+v", resp)
	}
}

func TestRoundTrip_Error(t *testing.T) {
	original := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-bad", MsgType: usp.Header_ERROR},
		Body: &usp.Body{MsgBody: &usp.Body_Error{Error: &usp.Error{
			ErrCode: 7000,
			ErrMsg:  "Test error",
		}}},
	}
	_, msg := roundtrip(t, original)
	if msg.GetBody().GetError() == nil || msg.GetBody().GetError().GetErrCode() != 7000 {
		t.Fatalf("error message lost in round-trip")
	}
}

func TestDecodeRecord_EmptyEnvelope(t *testing.T) {
	if _, err := DecodeRecord(nil); err == nil {
		t.Fatal("expected error for nil envelope")
	}
	if _, err := DecodeRecord([]byte{}); err == nil {
		t.Fatal("expected error for empty envelope")
	}
}

func TestDecodeRecord_Garbage(t *testing.T) {
	if _, err := DecodeRecord([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF}); err == nil {
		t.Fatal("expected error for garbage envelope")
	}
}

func TestDecodeMessage_SessionContextRejected(t *testing.T) {
	rec := &usp_record.Record{
		Version: "1.5",
		ToId:    testControllerID,
		FromId:  testAgentID,
		RecordType: &usp_record.Record_SessionContext{
			SessionContext: &usp_record.SessionContextRecord{SessionId: 1},
		},
	}
	if _, err := DecodeMessage(rec); !errors.Is(err, ErrSessionContextNotImplemented) {
		t.Fatalf("expected ErrSessionContextNotImplemented, got %v", err)
	}
}

func TestDecodeMessage_MQTTConnectIsNotMessage(t *testing.T) {
	rec := &usp_record.Record{
		Version: "1.5",
		ToId:    testControllerID,
		FromId:  testAgentID,
		RecordType: &usp_record.Record_MqttConnect{
			MqttConnect: &usp_record.MQTTConnectRecord{
				Version:         usp_record.MQTTConnectRecord_V5,
				SubscribedTopic: "usp/v1/agent/" + testAgentID,
			},
		},
	}
	if _, err := DecodeMessage(rec); !errors.Is(err, ErrUnsupportedRecordType) {
		t.Fatalf("expected ErrUnsupportedRecordType, got %v", err)
	}
}

func TestDecodeMessage_NilRecord(t *testing.T) {
	if _, err := DecodeMessage(nil); err == nil {
		t.Fatal("expected error for nil record")
	}
}

func TestEncodeMessage_NilMessage(t *testing.T) {
	if _, err := EncodeMessage(nil); err == nil {
		t.Fatal("expected error for nil message")
	}
}
