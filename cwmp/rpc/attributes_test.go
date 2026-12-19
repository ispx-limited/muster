package rpc

import (
	"strings"
	"testing"
)

func TestMarshalGetParameterAttributes(t *testing.T) {
	data, err := MarshalGetParameterAttributes("1", "urn:dslforum-org:cwmp-1-2", &GetParameterAttributesRequest{
		ParameterNames: []string{"Device.WANDevice.1.WANConnectionDevice.1.WANIPConnection.2.ExternalIPAddress"},
	})
	if err != nil {
		t.Fatalf("MarshalGetParameterAttributes() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "<cwmp:GetParameterAttributes>") {
		t.Error("missing cwmp:GetParameterAttributes element")
	}
	if !strings.Contains(s, "ExternalIPAddress</string>") {
		t.Error("missing parameter name")
	}
	if _, err := MarshalGetParameterAttributes("1", "ns", &GetParameterAttributesRequest{}); err == nil {
		t.Error("empty parameter_names must error")
	}
}

func TestMarshalSetParameterAttributes(t *testing.T) {
	data, err := MarshalSetParameterAttributes("2", "urn:dslforum-org:cwmp-1-2", &SetParameterAttributesRequest{
		Parameters: []SetParameterAttribute{{
			Name:               "Device.X.Enable",
			NotificationChange: true,
			Notification:       2,
			AccessListChange:   true,
			AccessList:         []string{"Subscriber"},
		}},
	})
	if err != nil {
		t.Fatalf("MarshalSetParameterAttributes() error = %v", err)
	}
	s := string(data)
	for _, want := range []string{
		"<cwmp:SetParameterAttributes>",
		"<Name>Device.X.Enable</Name>",
		"<NotificationChange>1</NotificationChange>",
		"<Notification>2</Notification>",
		"<AccessListChange>1</AccessListChange>",
		"<string>Subscriber</string>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in output", want)
		}
	}
}

func TestMarshalSetParameterAttributes_Invalid(t *testing.T) {
	if _, err := MarshalSetParameterAttributes("1", "ns", &SetParameterAttributesRequest{}); err == nil {
		t.Error("empty parameters must error")
	}
	if _, err := MarshalSetParameterAttributes("1", "ns", &SetParameterAttributesRequest{
		Parameters: []SetParameterAttribute{{Name: "Device.X", Notification: 7, NotificationChange: true}},
	}); err == nil {
		t.Error("notification 7 must error")
	}
}

func TestParseGetParameterAttributesResponse(t *testing.T) {
	inner := `<ParameterList soap-enc:arrayType="cwmp:ParameterAttributeStruct[1]">
		<ParameterAttributeStruct>
			<Name>Device.X.Enable</Name>
			<Notification>1</Notification>
			<AccessList soap-enc:arrayType="xsd:string[1]"><string>Subscriber</string></AccessList>
		</ParameterAttributeStruct>
	</ParameterList>`
	resp, err := ParseGetParameterAttributesResponse([]byte(inner))
	if err != nil {
		t.Fatalf("ParseGetParameterAttributesResponse() error = %v", err)
	}
	if len(resp.Parameters) != 1 {
		t.Fatalf("parameters = %d, want 1", len(resp.Parameters))
	}
	p := resp.Parameters[0]
	if p.Name != "Device.X.Enable" || p.Notification != 1 {
		t.Errorf("parsed = %+v", p)
	}
	if len(p.AccessList) != 1 || p.AccessList[0] != "Subscriber" {
		t.Errorf("access list = %v", p.AccessList)
	}
}
