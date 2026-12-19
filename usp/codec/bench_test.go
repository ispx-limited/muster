package codec

import (
	"fmt"
	"testing"

	"github.com/ispx-limited/muster/usp/codec/usp"
)

func benchGetResponse() *usp.Msg {
	results := make(map[string]string, 50)
	for i := 0; i < 50; i++ {
		results[fmt.Sprintf("Stats.Param%d", i)] = fmt.Sprintf("%d", i*1000)
	}
	return &usp.Msg{
		Header: &usp.Header{MsgId: "msg-1", MsgType: usp.Header_GET_RESP},
		Body: &usp.Body{MsgBody: &usp.Body_Response{Response: &usp.Response{
			RespType: &usp.Response_GetResp{GetResp: &usp.GetResp{
				ReqPathResults: []*usp.GetResp_RequestedPathResult{{
					RequestedPath: "Device.WiFi.Radio.1.",
					ResolvedPathResults: []*usp.GetResp_ResolvedPathResult{{
						ResolvedPath: "Device.WiFi.Radio.1.",
						ResultParams: results,
					}},
				}},
			}},
		}}},
	}
}

// BenchmarkDecodeGetResponse is the work of reading one agent's answer
// to a Get of 50 parameters, Record and Message.
func BenchmarkDecodeGetResponse(b *testing.B) {
	wire, err := EncodeWrapped(benchGetResponse(), "os::00259E-ABC123456", "self::controller-01")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(wire)))
	for b.Loop() {
		if _, _, err := Decode(wire); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEncodeGetRequest is the work of writing one Get request.
func BenchmarkEncodeGetRequest(b *testing.B) {
	msg := &usp.Msg{
		Header: &usp.Header{MsgId: "msg-1", MsgType: usp.Header_GET},
		Body: &usp.Body{MsgBody: &usp.Body_Request{Request: &usp.Request{
			ReqType: &usp.Request_Get{Get: &usp.Get{ParamPaths: []string{"Device.WiFi.Radio.*.Channel"}}},
		}}},
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := EncodeWrapped(msg, "self::controller-01", "os::00259E-ABC123456"); err != nil {
			b.Fatal(err)
		}
	}
}
