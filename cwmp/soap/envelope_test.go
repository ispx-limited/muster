package soap

import (
	"testing"
)

func TestParse_StandardPrefix(t *testing.T) {
	data := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
  <soap:Header>
    <cwmp:ID soap:mustUnderstand="1">test-id-123</cwmp:ID>
  </soap:Header>
  <soap:Body>
    <cwmp:Inform>
      <DeviceId><OUI>00259E</OUI></DeviceId>
    </cwmp:Inform>
  </soap:Body>
</soap:Envelope>`)

	env, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if env.Header == nil {
		t.Fatal("Header is nil")
	}
	if env.Header.ID != "test-id-123" {
		t.Errorf("Header.ID = %q, want %q", env.Header.ID, "test-id-123")
	}
	if env.Header.CWMPNamespace != "urn:dslforum-org:cwmp-1-2" {
		t.Errorf("Header.CWMPNamespace = %q, want cwmp-1-2", env.Header.CWMPNamespace)
	}
	if env.Body.Method != "Inform" {
		t.Errorf("Body.Method = %q, want %q", env.Body.Method, "Inform")
	}
	if env.Body.ChildCount != 1 {
		t.Errorf("Body.ChildCount = %d, want 1", env.Body.ChildCount)
	}
	if len(env.Body.InnerXML) == 0 {
		t.Error("Body.InnerXML is empty")
	}
}

func TestParse_SOAPENVPrefix(t *testing.T) {
	data := []byte(`<?xml version="1.0"?>
<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/"
                   xmlns:cwmp="urn:dslforum-org:cwmp-1-0">
  <SOAP-ENV:Header>
    <cwmp:ID SOAP-ENV:mustUnderstand="1">abc</cwmp:ID>
  </SOAP-ENV:Header>
  <SOAP-ENV:Body>
    <cwmp:Inform><DeviceId><OUI>001122</OUI></DeviceId></cwmp:Inform>
  </SOAP-ENV:Body>
</SOAP-ENV:Envelope>`)

	env, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if env.Header.ID != "abc" {
		t.Errorf("Header.ID = %q, want %q", env.Header.ID, "abc")
	}
	if env.CWMPNamespace() != "urn:dslforum-org:cwmp-1-0" {
		t.Errorf("CWMPNamespace() = %q, want cwmp-1-0", env.CWMPNamespace())
	}
}

func TestParse_SoapenvPrefix(t *testing.T) {
	data := []byte(`<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"
                      xmlns:cwmp="urn:dslforum-org:cwmp-1-4">
  <soapenv:Header>
    <cwmp:ID soapenv:mustUnderstand="1">xyz</cwmp:ID>
  </soapenv:Header>
  <soapenv:Body>
    <cwmp:Inform><DeviceId><OUI>AABBCC</OUI></DeviceId></cwmp:Inform>
  </soapenv:Body>
</soapenv:Envelope>`)

	env, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if env.Header.ID != "xyz" {
		t.Errorf("Header.ID = %q, want %q", env.Header.ID, "xyz")
	}
	if env.CWMPNamespace() != "urn:dslforum-org:cwmp-1-4" {
		t.Errorf("CWMPNamespace() = %q, want cwmp-1-4", env.CWMPNamespace())
	}
}

func TestParse_NoHeader(t *testing.T) {
	data := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
  <soap:Body>
    <cwmp:Inform><DeviceId><OUI>00259E</OUI></DeviceId></cwmp:Inform>
  </soap:Body>
</soap:Envelope>`)

	env, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if env.Header != nil {
		t.Error("expected Header to be nil when no header present")
	}
	if env.Body.Method != "Inform" {
		t.Errorf("Body.Method = %q, want %q", env.Body.Method, "Inform")
	}
}

func TestParse_MultipleBodies(t *testing.T) {
	data := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
  <soap:Header>
    <cwmp:ID soap:mustUnderstand="1">id1</cwmp:ID>
  </soap:Header>
  <soap:Body>
    <cwmp:Inform><DeviceId><OUI>00259E</OUI></DeviceId></cwmp:Inform>
    <cwmp:GetRPCMethods/>
  </soap:Body>
</soap:Envelope>`)

	env, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if env.Body.ChildCount != 2 {
		t.Errorf("Body.ChildCount = %d, want 2", env.Body.ChildCount)
	}
	if env.Body.Method != "Inform" {
		t.Errorf("Body.Method = %q, want first child %q", env.Body.Method, "Inform")
	}
}

func TestParse_MalformedXML(t *testing.T) {
	data := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><not closed`)

	_, err := Parse(data)
	if err == nil {
		t.Error("expected error for malformed XML")
	}
}

func TestIsCWMPNamespace(t *testing.T) {
	tests := []struct {
		uri  string
		want bool
	}{
		{"urn:dslforum-org:cwmp-1-0", true},
		{"urn:dslforum-org:cwmp-1-1", true},
		{"urn:dslforum-org:cwmp-1-2", true},
		{"urn:dslforum-org:cwmp-1-3", true},
		{"urn:dslforum-org:cwmp-1-4", true},
		{"http://schemas.xmlsoap.org/soap/envelope/", false},
		{"http://example.com/not-cwmp", false},
		{"urn:dslforum-org:cwmp-1-99", false},
		{"urn:dslforum-org:cwmp-1-", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := IsCWMPNamespace(tt.uri); got != tt.want {
			t.Errorf("IsCWMPNamespace(%q) = %v, want %v", tt.uri, got, tt.want)
		}
	}
}
