package rpc

import (
	"bytes"
	"testing"
)

// hostParam is a host's own parameter type, carrying a field the wire
// does not.
type hostParam struct {
	Name, Value, Type string
	Extra             bool
}

func TestMarshalSetParameterValuesOfMatchesMarshalSetParameterValues(t *testing.T) {
	req := &SetParameterValuesRequest{
		Parameters: []ParameterValue{
			{Name: "Device.WiFi.SSID.1.SSID", Value: "home", Type: "xsd:string"},
			{Name: "Device.WiFi.Radio.1.Channel", Value: "6", Type: "xsd:unsignedInt"},
		},
		ParameterKey: "k1",
	}
	want, err := MarshalSetParameterValues("7", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatal(err)
	}
	host := []hostParam{
		{Name: "Device.WiFi.SSID.1.SSID", Value: "home", Type: "xsd:string", Extra: true},
		{Name: "Device.WiFi.Radio.1.Channel", Value: "6", Type: "xsd:unsignedInt"},
	}
	got, err := MarshalSetParameterValuesOf("7", "urn:dslforum-org:cwmp-1-2", host, func(p *hostParam) (string, string, string) {
		return p.Name, p.Value, p.Type
	}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("envelopes differ:\n got %s\nwant %s", got, want)
	}
}

func TestParseParameterValuesIntoHostType(t *testing.T) {
	inner := []byte(`<ParameterList xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<ParameterValueStruct><Name>Device.WiFi.SSID.1.SSID</Name><Value xsi:type="xsd:string">home</Value></ParameterValueStruct>
<ParameterValueStruct><Name>Device.X_V.Count</Name><Value xsi:type="vnd:Counter">3</Value></ParameterValueStruct>
</ParameterList>`)
	want, err := ParseGetParameterValuesResponse(inner)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseParameterValues(inner, func(name, value, typ string) hostParam {
		return hostParam{Name: name, Value: value, Type: typ}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want.Parameters) {
		t.Fatalf("got %d parameters, want %d", len(got), len(want.Parameters))
	}
	for i, p := range want.Parameters {
		if got[i].Name != p.Name || got[i].Value != p.Value || got[i].Type != p.Type {
			t.Errorf("parameter %d = %+v, want %+v", i, got[i], p)
		}
	}
	if want.Parameters[0].Type != "xsd:string" || want.Parameters[1].Type != "vnd:Counter" {
		t.Errorf("types = %q, %q", want.Parameters[0].Type, want.Parameters[1].Type)
	}
}
