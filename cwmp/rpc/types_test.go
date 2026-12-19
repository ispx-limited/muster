package rpc

import (
	"encoding/json"
	"testing"
)

func TestGetParameterValuesRequest_JSON(t *testing.T) {
	req := GetParameterValuesRequest{
		ParameterNames: []string{"Device.DeviceInfo.SoftwareVersion", "Device.ManagementServer.URL"},
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got GetParameterValuesRequest
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(got.ParameterNames) != 2 {
		t.Errorf("ParameterNames len = %d, want 2", len(got.ParameterNames))
	}
}

func TestSetParameterValuesRequest_JSON(t *testing.T) {
	req := SetParameterValuesRequest{
		Parameters: []ParameterValue{
			{Name: "Device.ManagementServer.PeriodicInformInterval", Value: "300", Type: "xsd:unsignedInt"},
		},
		ParameterKey: "config-20260331",
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got SetParameterValuesRequest
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(got.Parameters) != 1 || got.ParameterKey != "config-20260331" {
		t.Errorf("round-trip failed: %+v", got)
	}
}

func TestRebootRequest_JSON(t *testing.T) {
	req := RebootRequest{CommandKey: "reboot-20260331"}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got RebootRequest
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.CommandKey != "reboot-20260331" {
		t.Errorf("CommandKey = %q", got.CommandKey)
	}
}

func TestParameterValue_OmitEmptyType(t *testing.T) {
	pv := ParameterValue{Name: "Device.X", Value: "1"}
	data, err := json.Marshal(pv)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	s := string(data)
	if s != `{"name":"Device.X","value":"1"}` {
		t.Errorf("unexpected JSON: %s", s)
	}
}
