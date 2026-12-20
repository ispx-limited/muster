package events

import (
	"encoding/json"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ispx-limited/muster/cmd/muster/internal/commands"
	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/cwmp/inform"
	"github.com/ispx-limited/muster/usp"
)

// The payloads are those docs/events.md lists. A field is added freely;
// one is never renamed or removed.

type device struct {
	OUI          string `json:"oui"`
	SerialNumber string `json:"serial_number"`
	ProductClass string `json:"product_class,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
}

func deviceOf(d inform.DeviceID) device {
	return device{OUI: d.OUI, SerialNumber: d.SerialNumber, ProductClass: d.ProductClass, Manufacturer: d.Manufacturer}
}

type parameter struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

const xsdNamespace = "http://www.w3.org/2001/XMLSchema"

func parametersOf(ps []inform.ParameterValue) []parameter {
	out := make([]parameter, len(ps))
	for i, p := range ps {
		t := p.TypeLocal
		if t != "" && (p.TypeNamespace == xsdNamespace || p.TypeNamespace == "") {
			t = "xsd:" + t
		}
		out[i] = parameter{Name: p.Name, Value: p.Value, Type: t}
	}
	return out
}

// CWMP publishes one engine event. An Inform publishes two:
// session.started and inform. s is nil for a CPE's RPC that arrived
// outside a session.
func CWMP[A any](b *Bus, s *cwmp.Session[A], e cwmp.Event) {
	sessionID, subject := "", ""
	if s != nil {
		sessionID, subject = s.ID(), s.Device().ID()
	}
	switch ev := e.(type) {
	case cwmp.SessionStarted:
		in := s.Inform()
		codes := make([]string, len(in.Events))
		for i, x := range in.Events {
			codes[i] = x.EventCode
		}
		subject := s.Device().ID()
		b.Publish(ev.Type(), subject, map[string]any{
			"session_id": s.ID(), "device": deviceOf(s.Device()), "event_codes": codes, "source_address": s.SourceAddress(),
		})
		b.Publish("muster.cwmp.inform", subject, map[string]any{
			"session_id": s.ID(), "device": deviceOf(s.Device()), "event_codes": codes,
			"max_envelopes": in.MaxEnvelopes, "current_time": in.CurrentTime, "retry_count": in.RetryCount,
			"parameters": parametersOf(in.ParameterList),
		})
	case cwmp.TransferCompleted:
		data := map[string]any{
			"session_id": sessionID, "command_key": ev.CommandKey, "autonomous": ev.Autonomous,
			"start_time": ev.StartTime, "complete_time": ev.CompleteTime,
		}
		if ev.FaultCode != 0 {
			data["fault"] = map[string]any{"code": ev.FaultCode, "string": ev.FaultString}
		}
		b.Publish(ev.Type(), subject, data)
	case cwmp.DUStateChangeCompleted:
		b.Publish(ev.Type(), subject, map[string]any{
			"session_id": sessionID, "command_key": ev.CommandKey, "autonomous": ev.Autonomous, "results": ev.Results,
		})
	case cwmp.DownloadRequested:
		b.Publish(ev.Type(), subject, map[string]any{
			"session_id": sessionID, "file_type": ev.FileType, "file_type_args": ev.FileTypeArgs,
		})
	case cwmp.SessionCompleted:
		b.Publish(ev.Type(), s.Device().ID(), map[string]any{
			"session_id": s.ID(), "duration_ms": ev.Duration.Milliseconds(), "requests_sent": ev.RequestsSent, "faults": ev.Faults,
		})
	case cwmp.SessionFailed:
		b.Publish(ev.Type(), s.Device().ID(), map[string]any{
			"session_id": s.ID(), "duration_ms": ev.Duration.Milliseconds(), "requests_sent": ev.RequestsSent, "faults": ev.Faults,
			"reason": ev.Reason.Error(),
		})
	case cwmp.RequestRejected:
		b.Publish(ev.Type(), subject, map[string]any{
			"session_id": sessionID, "stage": ev.Stage, "reason": ev.Reason.Error(),
		})
	case cwmp.AuthFailed:
		b.Publish(ev.Type(), "", map[string]any{
			"protocol": "cwmp", "source_address": ev.SourceAddress, "claimed_identity": ev.Device.ID(), "reason": ev.Reason.Error(),
		})
	}
}

var protoJSON = protojson.MarshalOptions{UseProtoNames: true}

// USP publishes one controller event.
func USP[A any](b *Bus, a *usp.Agent[A], e usp.Event) {
	switch ev := e.(type) {
	case usp.AgentConnected:
		b.Publish(ev.Type(), a.EndpointID, map[string]any{
			"endpoint_id": a.EndpointID, "transport": a.Transport, "source_address": a.SourceAddress,
		})
	case usp.AgentDisconnected:
		b.Publish(ev.Type(), a.EndpointID, map[string]any{
			"endpoint_id": a.EndpointID, "transport": a.Transport, "reason": ev.Reason,
		})
	case usp.Notified:
		data := map[string]any{}
		if raw, err := protoJSON.Marshal(ev.Notify); err == nil {
			_ = json.Unmarshal(raw, &data)
		}
		data["endpoint_id"] = a.EndpointID
		data["msg_id"] = ev.MsgID
		b.Publish(ev.Type(), a.EndpointID, data)
	case usp.ResponseUnmatched:
		b.Publish(ev.Type(), a.EndpointID, map[string]any{
			"endpoint_id": a.EndpointID, "msg_id": ev.MsgID, "msg_type": ev.MsgType,
		})
	case usp.AuthFailed:
		b.Publish(ev.Type(), "", map[string]any{
			"protocol": "usp", "source_address": ev.SourceAddress, "claimed_identity": ev.EndpointID, "reason": ev.Reason.Error(),
		})
	}
}

// Commands publishes one command queue event.
func Commands(b *Bus, e commands.Event) {
	switch ev := e.(type) {
	case commands.RPCCompleted:
		data := map[string]any{
			"session_id": ev.SessionID, "command_id": ev.CommandID, "index": ev.Index,
			"method": ev.Result.Method, "status": ev.Result.Status,
		}
		if ev.Result.Response != nil {
			data["response"] = ev.Result.Response
		}
		if ev.Result.Fault != nil {
			data["fault"] = ev.Result.Fault
		}
		b.Publish(ev.Type(), ev.DeviceID, data)
	case commands.CommandExpired:
		b.Publish(ev.Type(), ev.Command.DeviceID, map[string]any{"command_id": ev.Command.ID})
	case commands.CommandAborted:
		b.Publish(ev.Type(), ev.Command.DeviceID, map[string]any{
			"command_id": ev.Command.ID, "session_id": ev.Command.SessionID, "answered": ev.Answered,
		})
	}
}
