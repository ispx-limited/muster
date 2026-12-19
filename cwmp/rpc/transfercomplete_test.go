package rpc

import (
	"strings"
	"testing"
)

func TestParseTransferComplete_Success(t *testing.T) {
	inner := []byte(`
		<CommandKey>3f2a1b4c5d6e7f809192a3b4c5d6e7f8</CommandKey>
		<FaultStruct>
			<FaultCode>0</FaultCode>
			<FaultString></FaultString>
		</FaultStruct>
		<StartTime>2026-07-18T10:00:00Z</StartTime>
		<CompleteTime>2026-07-18T10:03:12Z</CompleteTime>`)

	tc, err := ParseTransferComplete(inner)
	if err != nil {
		t.Fatalf("ParseTransferComplete: %v", err)
	}
	if tc.CommandKey != "3f2a1b4c5d6e7f809192a3b4c5d6e7f8" {
		t.Errorf("CommandKey = %q", tc.CommandKey)
	}
	if tc.FaultCode != 0 {
		t.Errorf("FaultCode = %d, want 0", tc.FaultCode)
	}
	if tc.StartTime != "2026-07-18T10:00:00Z" || tc.CompleteTime != "2026-07-18T10:03:12Z" {
		t.Errorf("times = %q / %q", tc.StartTime, tc.CompleteTime)
	}
}

func TestParseTransferComplete_Fault(t *testing.T) {
	inner := []byte(`
		<CommandKey>ck-1</CommandKey>
		<FaultStruct>
			<FaultCode>9010</FaultCode>
			<FaultString>Download failure</FaultString>
		</FaultStruct>`)

	tc, err := ParseTransferComplete(inner)
	if err != nil {
		t.Fatalf("ParseTransferComplete: %v", err)
	}
	if tc.FaultCode != 9010 || tc.FaultString != "Download failure" {
		t.Errorf("fault = %d %q", tc.FaultCode, tc.FaultString)
	}
}

func TestMarshalTransferCompleteResponse(t *testing.T) {
	data, err := MarshalTransferCompleteResponse("id-9", "urn:dslforum-org:cwmp-1-2")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "<cwmp:TransferCompleteResponse") {
		t.Errorf("missing response element: %s", s)
	}
	if !strings.Contains(s, "id-9") {
		t.Error("missing cwmp:ID")
	}
}

func TestMarshalGetRPCMethodsResponse(t *testing.T) {
	data, err := MarshalGetRPCMethodsResponse("id-1", "urn:dslforum-org:cwmp-1-2", ACSSupportedMethods)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(data)
	for _, m := range []string{
		"Inform", "GetRPCMethods", "TransferComplete", "AutonomousTransferComplete",
		"DUStateChangeComplete", "AutonomousDUStateChangeComplete", "RequestDownload",
	} {
		if !strings.Contains(s, "<string>"+m+"</string>") {
			t.Errorf("MethodList missing %s", m)
		}
	}
	if !strings.Contains(s, `soap-enc:arrayType="xsd:string[7]"`) {
		t.Errorf("missing arrayType attr: %s", s)
	}
}
