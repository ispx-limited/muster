package rpc

import (
	"strings"
	"testing"
)

func TestMarshalGetRPCMethods(t *testing.T) {
	data, err := MarshalGetRPCMethods("id-1", "urn:dslforum-org:cwmp-1-0", &GetRPCMethodsRequest{})
	if err != nil {
		t.Fatalf("MarshalGetRPCMethods: %v", err)
	}
	if !strings.Contains(string(data), "GetRPCMethods") || !strings.Contains(string(data), "urn:dslforum-org:cwmp-1-0") {
		t.Errorf("unexpected envelope:\n%s", data)
	}
}

func TestParseGetRPCMethodsResponse(t *testing.T) {
	resp, err := ParseGetRPCMethodsResponse([]byte(`<MethodList soap-enc:arrayType="xsd:string[3]" xmlns:soap-enc="http://schemas.xmlsoap.org/soap/encoding/"><string>GetRPCMethods</string><string>GetParameterValues</string><string>Reboot</string></MethodList>`))
	if err != nil {
		t.Fatalf("ParseGetRPCMethodsResponse: %v", err)
	}
	want := []string{"GetRPCMethods", "GetParameterValues", "Reboot"}
	if strings.Join(resp.Methods, ",") != strings.Join(want, ",") {
		t.Errorf("methods = %v, want %v", resp.Methods, want)
	}

	empty, err := ParseGetRPCMethodsResponse([]byte(`<MethodList></MethodList>`))
	if err != nil || empty.Methods == nil || len(empty.Methods) != 0 {
		t.Errorf("empty list: got %+v, %v", empty, err)
	}
}
