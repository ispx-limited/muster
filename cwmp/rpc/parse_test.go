package rpc

import (
	"github.com/ispx-limited/muster/cwmp/soap"
	"testing"
)

func TestParseGetParameterValuesResponse(t *testing.T) {
	innerXML := []byte(`
		<ParameterList soap-enc:arrayType="cwmp:ParameterValueStruct[2]"
		               xmlns:soap-enc="http://schemas.xmlsoap.org/soap/encoding/">
			<ParameterValueStruct>
				<Name>Device.DeviceInfo.SoftwareVersion</Name>
				<Value xsi:type="xsd:string" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">1.0.0</Value>
			</ParameterValueStruct>
			<ParameterValueStruct>
				<Name>Device.ManagementServer.URL</Name>
				<Value xsi:type="xsd:string" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">http://acs.example.com</Value>
			</ParameterValueStruct>
		</ParameterList>
	`)
	resp, err := ParseGetParameterValuesResponse(innerXML)
	if err != nil {
		t.Fatalf("ParseGetParameterValuesResponse() error = %v", err)
	}
	if len(resp.Parameters) != 2 {
		t.Fatalf("Parameters len = %d, want 2", len(resp.Parameters))
	}
	if resp.Parameters[0].Name != "Device.DeviceInfo.SoftwareVersion" {
		t.Errorf("Param[0].Name = %q", resp.Parameters[0].Name)
	}
	if resp.Parameters[0].Value != "1.0.0" {
		t.Errorf("Param[0].Value = %q", resp.Parameters[0].Value)
	}
	if resp.Parameters[0].Type != "xsd:string" {
		t.Errorf("Param[0].Type = %q, want xsd:string", resp.Parameters[0].Type)
	}
}

func TestParseGetParameterValuesResponse_NoType(t *testing.T) {
	innerXML := []byte(`
		<ParameterList>
			<ParameterValueStruct>
				<Name>Device.X</Name>
				<Value>42</Value>
			</ParameterValueStruct>
		</ParameterList>
	`)
	resp, err := ParseGetParameterValuesResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.Parameters[0].Type != "" {
		t.Errorf("Type = %q, want empty", resp.Parameters[0].Type)
	}
}

func TestParseSetParameterValuesResponse(t *testing.T) {
	innerXML := []byte(`<Status>0</Status>`)
	resp, err := ParseSetParameterValuesResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.Status != 0 {
		t.Errorf("Status = %d, want 0", resp.Status)
	}
}

func TestParseSetParameterValuesResponse_Reboot(t *testing.T) {
	innerXML := []byte(`<Status>1</Status>`)
	resp, err := ParseSetParameterValuesResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.Status != 1 {
		t.Errorf("Status = %d, want 1", resp.Status)
	}
}

func TestParseSetParameterValuesResponse_InvalidStatus(t *testing.T) {
	innerXML := []byte(`<Status>5</Status>`)
	_, err := ParseSetParameterValuesResponse(innerXML)
	if err == nil {
		t.Error("expected error for invalid status 5")
	}
}

func TestParseRebootResponse(t *testing.T) {
	// RebootResponse is empty.
	innerXML := []byte(``)
	_, err := ParseRebootResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
}

func TestParseRebootResponse_WithContent(t *testing.T) {
	// Some CPEs might include whitespace or empty elements.
	innerXML := []byte(`   `)
	_, err := ParseRebootResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
}

func TestParseGetParameterNamesResponse(t *testing.T) {
	innerXML := []byte(`
		<ParameterList>
			<ParameterInfoStruct>
				<Name>Device.WiFi.SSID.1.SSID</Name>
				<Writable>1</Writable>
			</ParameterInfoStruct>
			<ParameterInfoStruct>
				<Name>Device.WiFi.SSID.1.Enable</Name>
				<Writable>true</Writable>
			</ParameterInfoStruct>
			<ParameterInfoStruct>
				<Name>Device.WiFi.SSID.1.Status</Name>
				<Writable>0</Writable>
			</ParameterInfoStruct>
			<ParameterInfoStruct>
				<Name>Device.WiFi.SSID.1.BSSID</Name>
				<Writable>false</Writable>
			</ParameterInfoStruct>
		</ParameterList>
	`)
	resp, err := ParseGetParameterNamesResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if len(resp.ParameterList) != 4 {
		t.Fatalf("ParameterList len = %d, want 4", len(resp.ParameterList))
	}
	// "1" is true
	if !resp.ParameterList[0].Writable {
		t.Error("Writable '1' should be true")
	}
	// "true" is true
	if !resp.ParameterList[1].Writable {
		t.Error("Writable 'true' should be true")
	}
	// "0" is false
	if resp.ParameterList[2].Writable {
		t.Error("Writable '0' should be false")
	}
	// "false" is false
	if resp.ParameterList[3].Writable {
		t.Error("Writable 'false' should be false")
	}
	if resp.ParameterList[0].Name != "Device.WiFi.SSID.1.SSID" {
		t.Errorf("Name = %q", resp.ParameterList[0].Name)
	}
}

func TestParseGetParameterNamesResponse_WritableOmitted(t *testing.T) {
	// A non-compliant CPE omits Writable, which defaults to false.
	innerXML := []byte(`
		<ParameterList>
			<ParameterInfoStruct>
				<Name>Device.X</Name>
			</ParameterInfoStruct>
		</ParameterList>
	`)
	resp, err := ParseGetParameterNamesResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.ParameterList[0].Writable {
		t.Error("Writable should default to false when omitted")
	}
}

func TestParseDownloadResponse_Status0(t *testing.T) {
	innerXML := []byte(`
		<Status>0</Status>
		<StartTime>2024-01-01T00:00:00Z</StartTime>
		<CompleteTime>2024-01-01T00:01:00Z</CompleteTime>
	`)
	resp, err := ParseDownloadResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.Status != 0 {
		t.Errorf("Status = %d, want 0", resp.Status)
	}
	if resp.CompleteTime != "2024-01-01T00:01:00Z" {
		t.Errorf("CompleteTime = %q", resp.CompleteTime)
	}
}

func TestParseDownloadResponse_Status1(t *testing.T) {
	// Status=1: the transfer was accepted and has not completed.
	innerXML := []byte(`
		<Status>1</Status>
		<StartTime>0001-01-01T00:00:00Z</StartTime>
		<CompleteTime>0001-01-01T00:00:00Z</CompleteTime>
	`)
	resp, err := ParseDownloadResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.Status != 1 {
		t.Errorf("Status = %d, want 1 (async)", resp.Status)
	}
}

func TestParseUploadResponse(t *testing.T) {
	innerXML := []byte(`
		<Status>0</Status>
		<StartTime>2024-01-01T00:00:00Z</StartTime>
		<CompleteTime>2024-01-01T00:00:30Z</CompleteTime>
	`)
	resp, err := ParseUploadResponse(innerXML)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if resp.Status != 0 {
		t.Errorf("Status = %d, want 0", resp.Status)
	}
}

func TestParseFactoryResetResponse(t *testing.T) {
	_, err := ParseFactoryResetResponse([]byte(``))
	if err != nil {
		t.Fatalf("error = %v", err)
	}
}

// Most CPEs declare xsi and xsd on the envelope, not on each value.
func TestTypesDeclaredOnTheEnvelope(t *testing.T) {
	env, err := soap.Parse([]byte(`<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:dslforum-org:cwmp-1-0" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema"><soap:Header><cwmp:ID soap:mustUnderstand="1">1</cwmp:ID></soap:Header><soap:Body><cwmp:GetParameterValuesResponse><ParameterList><ParameterValueStruct><Name>A.B</Name><Value xsi:type="xsd:unsignedInt">300</Value></ParameterValueStruct></ParameterList></cwmp:GetParameterValuesResponse></soap:Body></soap:Envelope>`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ParseGetParameterValuesResponse(env.Body.InnerXML)
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Parameters[0].Type; got != "xsd:unsignedInt" {
		t.Errorf("type = %q, want xsd:unsignedInt", got)
	}
}
