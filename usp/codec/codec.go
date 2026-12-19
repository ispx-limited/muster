// Package codec encodes and decodes the TR-369 USP Record (envelope) and
// Message (payload) protobuf schemas.
//
// The wire format is two layers:
//
//  1. The Record carries to_id, from_id, payload_security, the MAC
//     signature or sender certificate, and one of several record types
//     (no_session_context, session_context, mqtt_connect and others).
//  2. The Msg sits inside Record.NoSessionContext.payload, or inside a
//     fragment of session_context.payload for an E2E session. It carries
//     Header.msg_id and a Body that is a request, a response or an error.
//
// session_context records are not decoded into messages here: they need
// the session context state machine of TR-369 section 4.1.3. A caller
// that gets one from DecodeRecord has the Record and handles the session
// itself; DecodeMessage returns ErrSessionContextNotImplemented.
//
// The .proto files in proto/ are the Broadband Forum's, with go_package
// set for this module. Regenerate from the repository root with:
//
//	protoc --proto_path=usp/codec/proto \
//	       --go_out=. --go_opt=module=github.com/ispx-limited/muster \
//	       usp/codec/proto/usp_record.proto usp/codec/proto/usp_msg.proto
package codec

import (
	"errors"
	"fmt"

	"github.com/ispx-limited/muster/usp/codec/usp"
	"github.com/ispx-limited/muster/usp/codec/usp_record"
	"google.golang.org/protobuf/proto"
)

// ErrSessionContextNotImplemented is returned when DecodeMessage is
// called on a Record whose record_type is session_context.
var ErrSessionContextNotImplemented = errors.New("usp/codec: session_context records are not supported")

// ErrUnsupportedRecordType is returned when DecodeMessage is called on
// a Record whose record_type carries no inner USP Message
// (mqtt_connect, websocket_connect, stomp_connect, uds_connect,
// disconnect). Callers handle these via Record.GetMqttConnect() etc.
// directly without going through DecodeMessage.
var ErrUnsupportedRecordType = errors.New("usp/codec: record type does not carry a USP Message")

// DecodeRecord proto-unmarshals raw envelope bytes into a Record.
// Returns a wrapped error on malformed input.
func DecodeRecord(envelope []byte) (*usp_record.Record, error) {
	if len(envelope) == 0 {
		return nil, fmt.Errorf("usp/codec: empty envelope")
	}
	rec := &usp_record.Record{}
	if err := proto.Unmarshal(envelope, rec); err != nil {
		return nil, fmt.Errorf("usp/codec: unmarshal record: %w", err)
	}
	return rec, nil
}

// DecodeMessage extracts the inner USP Msg from a Record's
// no_session_context payload. Returns ErrSessionContextNotImplemented
// for session_context Records, ErrUnsupportedRecordType for connect /
// disconnect Records.
func DecodeMessage(rec *usp_record.Record) (*usp.Msg, error) {
	if rec == nil {
		return nil, fmt.Errorf("usp/codec: nil record")
	}
	switch rt := rec.RecordType.(type) {
	case *usp_record.Record_NoSessionContext:
		if rt.NoSessionContext == nil || len(rt.NoSessionContext.Payload) == 0 {
			return nil, fmt.Errorf("usp/codec: no_session_context payload empty")
		}
		msg := &usp.Msg{}
		if err := proto.Unmarshal(rt.NoSessionContext.Payload, msg); err != nil {
			return nil, fmt.Errorf("usp/codec: unmarshal message: %w", err)
		}
		return msg, nil
	case *usp_record.Record_SessionContext:
		return nil, ErrSessionContextNotImplemented
	default:
		return nil, ErrUnsupportedRecordType
	}
}

// Decode is the convenience pair-wise call for the common
// no_session_context path: takes envelope bytes, returns the Record +
// inner Msg in a single call. Callers needing per-step error handling
// (or session_context handling) use DecodeRecord + DecodeMessage
// separately.
func Decode(envelope []byte) (*usp_record.Record, *usp.Msg, error) {
	rec, err := DecodeRecord(envelope)
	if err != nil {
		return nil, nil, err
	}
	msg, err := DecodeMessage(rec)
	if err != nil {
		return rec, nil, err
	}
	return rec, msg, nil
}

// EncodeRecord marshals a Record into envelope bytes.
func EncodeRecord(rec *usp_record.Record) ([]byte, error) {
	if rec == nil {
		return nil, fmt.Errorf("usp/codec: nil record")
	}
	out, err := proto.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("usp/codec: marshal record: %w", err)
	}
	return out, nil
}

// EncodeMessage marshals a Msg into payload bytes (the inner protobuf
// that gets stuffed into Record.NoSessionContext.payload).
func EncodeMessage(msg *usp.Msg) ([]byte, error) {
	if msg == nil {
		return nil, fmt.Errorf("usp/codec: nil message")
	}
	out, err := proto.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("usp/codec: marshal message: %w", err)
	}
	return out, nil
}

// WrapMessage builds a no_session_context Record carrying msg, with
// the supplied to/from endpoint IDs and version. PayloadSecurity is
// PLAINTEXT: TLS at the MTP protects the transport, and USP payload
// encryption (E2E sessions) is not supported.
func WrapMessage(msg *usp.Msg, fromID, toID string) (*usp_record.Record, error) {
	payload, err := EncodeMessage(msg)
	if err != nil {
		return nil, err
	}
	return &usp_record.Record{
		Version:         "1.5",
		ToId:            toID,
		FromId:          fromID,
		PayloadSecurity: usp_record.Record_PLAINTEXT,
		RecordType: &usp_record.Record_NoSessionContext{
			NoSessionContext: &usp_record.NoSessionContextRecord{
				Payload: payload,
			},
		},
	}, nil
}

// EncodeWrapped is shorthand for EncodeRecord(WrapMessage(msg, from, to)).
func EncodeWrapped(msg *usp.Msg, fromID, toID string) ([]byte, error) {
	rec, err := WrapMessage(msg, fromID, toID)
	if err != nil {
		return nil, err
	}
	return EncodeRecord(rec)
}
