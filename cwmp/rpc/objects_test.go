package rpc

import (
	"strings"
	"testing"
)

func TestMarshalAddObject(t *testing.T) {
	data, err := MarshalAddObject("id-1", "urn:dslforum-org:cwmp-1-2", &AddObjectRequest{
		ObjectName:   "Device.WiFi.SSID.",
		ParameterKey: "pk-1",
	})
	if err != nil {
		t.Fatalf("MarshalAddObject: %v", err)
	}
	s := string(data)
	for _, want := range []string{
		"<cwmp:AddObject>",
		"<ObjectName>Device.WiFi.SSID.</ObjectName>",
		"<ParameterKey>pk-1</ParameterKey>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in:\n%s", want, s)
		}
	}
}

func TestMarshalDeleteObject(t *testing.T) {
	data, err := MarshalDeleteObject("id-1", "urn:dslforum-org:cwmp-1-2", &DeleteObjectRequest{
		ObjectName: "Device.WiFi.SSID.3.",
	})
	if err != nil {
		t.Fatalf("MarshalDeleteObject: %v", err)
	}
	s := string(data)
	for _, want := range []string{
		"<cwmp:DeleteObject>",
		"<ObjectName>Device.WiFi.SSID.3.</ObjectName>",
		"<ParameterKey></ParameterKey>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in:\n%s", want, s)
		}
	}
}

func TestObjectRPCsRefuseBadPaths(t *testing.T) {
	for _, path := range []string{"", "Device.WiFi.SSID"} {
		if _, err := MarshalAddObject("id", "urn:dslforum-org:cwmp-1-2", &AddObjectRequest{ObjectName: path}); err == nil {
			t.Errorf("AddObject %q: want an error", path)
		}
		if _, err := MarshalDeleteObject("id", "urn:dslforum-org:cwmp-1-2", &DeleteObjectRequest{ObjectName: path}); err == nil {
			t.Errorf("DeleteObject %q: want an error", path)
		}
	}
}

func TestParseAddObjectResponse(t *testing.T) {
	resp, err := ParseAddObjectResponse([]byte(`<InstanceNumber>4</InstanceNumber><Status>1</Status>`))
	if err != nil {
		t.Fatalf("ParseAddObjectResponse: %v", err)
	}
	if resp.InstanceNumber != 4 || resp.Status != 1 {
		t.Errorf("got %+v", resp)
	}
	if _, err := ParseAddObjectResponse([]byte(`<InstanceNumber>0</InstanceNumber><Status>0</Status>`)); err == nil {
		t.Error("instance number 0: want an error")
	}
	if _, err := ParseAddObjectResponse([]byte(`<InstanceNumber>1</InstanceNumber><Status>2</Status>`)); err == nil {
		t.Error("status 2: want an error")
	}
}

func TestParseDeleteObjectResponse(t *testing.T) {
	resp, err := ParseDeleteObjectResponse([]byte(`<Status>0</Status>`))
	if err != nil || resp.Status != 0 {
		t.Fatalf("got %+v, %v", resp, err)
	}
	if _, err := ParseDeleteObjectResponse([]byte(`<Status>5</Status>`)); err == nil {
		t.Error("status 5: want an error")
	}
}
