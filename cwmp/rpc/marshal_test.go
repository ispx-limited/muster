package rpc

import (
	"strings"
	"testing"
)

func TestMarshalGetParameterValues(t *testing.T) {
	req := &GetParameterValuesRequest{
		ParameterNames: []string{
			"Device.DeviceInfo.SoftwareVersion",
			"Device.ManagementServer.URL",
		},
	}
	data, err := MarshalGetParameterValues("1", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalGetParameterValues() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "GetParameterValues") {
		t.Error("missing GetParameterValues element")
	}
	if !strings.Contains(s, `xsd:string[2]`) {
		t.Error("missing arrayType attribute")
	}
	if !strings.Contains(s, "<string>Device.DeviceInfo.SoftwareVersion</string>") {
		t.Error("missing first parameter name")
	}
	if !strings.Contains(s, "<string>Device.ManagementServer.URL</string>") {
		t.Error("missing second parameter name")
	}
	if !strings.Contains(s, ">1<") {
		t.Error("missing cwmp:ID")
	}
}

func TestMarshalGetParameterValues_Empty(t *testing.T) {
	req := &GetParameterValuesRequest{ParameterNames: []string{}}
	data, err := MarshalGetParameterValues("1", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalGetParameterValues() error = %v", err)
	}
	if !strings.Contains(string(data), `xsd:string[0]`) {
		t.Error("missing arrayType for empty list")
	}
}

func TestMarshalSetParameterValues(t *testing.T) {
	req := &SetParameterValuesRequest{
		Parameters: []ParameterValue{
			{Name: "Device.ManagementServer.PeriodicInformInterval", Value: "300", Type: "xsd:unsignedInt"},
		},
		ParameterKey: "config-20260331",
	}
	data, err := MarshalSetParameterValues("2", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalSetParameterValues() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "SetParameterValues") {
		t.Error("missing SetParameterValues element")
	}
	if !strings.Contains(s, `cwmp:ParameterValueStruct[1]`) {
		t.Error("missing arrayType attribute")
	}
	if !strings.Contains(s, "<Name>Device.ManagementServer.PeriodicInformInterval</Name>") {
		t.Error("missing parameter name")
	}
	if !strings.Contains(s, "300") {
		t.Error("missing parameter value")
	}
	if !strings.Contains(s, "<ParameterKey>config-20260331</ParameterKey>") {
		t.Error("missing ParameterKey")
	}
}

func TestMarshalReboot(t *testing.T) {
	req := &RebootRequest{CommandKey: "reboot-20260331"}
	data, err := MarshalReboot("3", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalReboot() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "Reboot") {
		t.Error("missing Reboot element")
	}
	if !strings.Contains(s, "<CommandKey>reboot-20260331</CommandKey>") {
		t.Error("missing CommandKey")
	}
}

func TestMarshalGetParameterNames(t *testing.T) {
	req := &GetParameterNamesRequest{
		ParameterPath: "Device.WiFi.SSID.",
		NextLevel:     false,
	}
	data, err := MarshalGetParameterNames("4", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalGetParameterNames() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "GetParameterNames") {
		t.Error("missing GetParameterNames element")
	}
	if !strings.Contains(s, "<ParameterPath>Device.WiFi.SSID.</ParameterPath>") {
		t.Error("missing ParameterPath")
	}
	if !strings.Contains(s, "<NextLevel>0</NextLevel>") {
		t.Error("NextLevel should be '0' for false (xsdBool)")
	}
	// Should NOT contain arrayType (simple elements, not array-wrapped)
	if strings.Contains(s, "arrayType") {
		t.Error("GPN should not use arrayType, its elements are simple")
	}
}

func TestMarshalGetParameterNames_NextLevelTrue(t *testing.T) {
	req := &GetParameterNamesRequest{ParameterPath: "Device.", NextLevel: true}
	data, err := MarshalGetParameterNames("5", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(string(data), "<NextLevel>1</NextLevel>") {
		t.Error("NextLevel should be '1' for true (xsdBool)")
	}
}

func TestMarshalDownload(t *testing.T) {
	req := &DownloadRequest{
		CommandKey:     "fw-upgrade-001",
		FileType:       "1 Firmware Upgrade Image",
		URL:            "http://files.example.com/firmware.bin",
		Username:       "admin",
		Password:       "secret",
		FileSize:       1048576,
		TargetFileName: "firmware.bin",
		DelaySeconds:   0,
	}
	data, err := MarshalDownload("6", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalDownload() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "Download") {
		t.Error("missing Download element")
	}
	if !strings.Contains(s, "<FileType>1 Firmware Upgrade Image</FileType>") {
		t.Error("missing FileType")
	}
	if !strings.Contains(s, "<URL>http://files.example.com/firmware.bin</URL>") {
		t.Error("missing URL")
	}
	if !strings.Contains(s, "<FileSize>1048576</FileSize>") {
		t.Error("missing FileSize")
	}
}

func TestMarshalUpload(t *testing.T) {
	req := &UploadRequest{
		CommandKey: "log-upload-001",
		FileType:   "2 Vendor Log File",
		URL:        "http://files.example.com/upload",
	}
	data, err := MarshalUpload("7", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalUpload() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "Upload") {
		t.Error("missing Upload element")
	}
	if !strings.Contains(s, "<FileType>2 Vendor Log File</FileType>") {
		t.Error("missing FileType")
	}
}

func TestMarshalFactoryReset(t *testing.T) {
	data, err := MarshalFactoryReset("8", "urn:dslforum-org:cwmp-1-2", &FactoryResetRequest{})
	if err != nil {
		t.Fatalf("MarshalFactoryReset() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "FactoryReset") {
		t.Error("missing FactoryReset element")
	}
}
