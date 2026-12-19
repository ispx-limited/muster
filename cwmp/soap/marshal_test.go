package soap

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestMarshalEnvelope_Basic(t *testing.T) {
	type testBody struct {
		XMLName xml.Name `xml:"cwmp:TestRPC"`
		Value   string   `xml:"Value"`
	}
	body := testBody{Value: "hello"}

	data, err := MarshalEnvelope("id-1", "urn:dslforum-org:cwmp-1-2", body)
	if err != nil {
		t.Fatalf("MarshalEnvelope() error = %v", err)
	}
	s := string(data)

	if !strings.HasPrefix(s, "<?xml") {
		t.Error("missing XML declaration")
	}
	if !strings.Contains(s, `xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"`) {
		t.Error("missing SOAP namespace")
	}
	if !strings.Contains(s, `xmlns:cwmp="urn:dslforum-org:cwmp-1-2"`) {
		t.Error("missing CWMP namespace")
	}
	if !strings.Contains(s, `mustUnderstand="1"`) {
		t.Error("missing mustUnderstand attribute")
	}
	if !strings.Contains(s, ">id-1<") {
		t.Error("missing cwmp:ID value")
	}
	if !strings.Contains(s, "<Value>hello</Value>") {
		t.Error("missing body content")
	}
}

func TestMarshalEnvelope_NoID(t *testing.T) {
	type testBody struct {
		XMLName xml.Name `xml:"cwmp:Test"`
	}
	data, err := MarshalEnvelope("", "urn:dslforum-org:cwmp-1-2", testBody{})
	if err != nil {
		t.Fatalf("MarshalEnvelope() error = %v", err)
	}
	if strings.Contains(string(data), "mustUnderstand") {
		t.Error("should not include header when ID is empty")
	}
}

func TestMarshalEnvelope_DefaultNamespace(t *testing.T) {
	type testBody struct {
		XMLName xml.Name `xml:"cwmp:Test"`
	}
	data, err := MarshalEnvelope("id", "", testBody{})
	if err != nil {
		t.Fatalf("MarshalEnvelope() error = %v", err)
	}
	if !strings.Contains(string(data), "cwmp-1-2") {
		t.Error("should default to cwmp-1-2")
	}
}

func TestMarshalEnvelope_IncludesSchemaNamespaces(t *testing.T) {
	type testBody struct {
		XMLName xml.Name `xml:"cwmp:Test"`
	}
	data, err := MarshalEnvelope("id", "urn:dslforum-org:cwmp-1-2", testBody{})
	if err != nil {
		t.Fatalf("MarshalEnvelope() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, `xmlns:xsd="http://www.w3.org/2001/XMLSchema"`) {
		t.Error("missing xsd namespace")
	}
	if !strings.Contains(s, `xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"`) {
		t.Error("missing xsi namespace")
	}
	if !strings.Contains(s, `xmlns:soap-enc="http://schemas.xmlsoap.org/soap/encoding/"`) {
		t.Error("missing soap-enc namespace")
	}
}

// TestMarshalEnvelope_UnrecognizedNamespaceFallsBack verifies the
// namespace guard: an envelope must never ship a cwmp namespace no CPE
// recognizes (a CPE validates it against the versions it speaks and
// rejects the whole envelope otherwise).
func TestMarshalEnvelope_UnrecognizedNamespaceFallsBack(t *testing.T) {
	type body struct {
		XMLName xml.Name `xml:"cwmp:GetRPCMethods"`
	}
	for _, ns := range []string{"", "urn:not-a-cwmp-namespace", "http://schemas.xmlsoap.org/soap/envelope/"} {
		out, err := MarshalEnvelope("1", ns, body{})
		if err != nil {
			t.Fatalf("ns %q: %v", ns, err)
		}
		if !strings.Contains(string(out), `xmlns:cwmp="urn:dslforum-org:cwmp-1-2"`) {
			t.Errorf("ns %q: envelope did not fall back to cwmp-1-2:\n%s", ns, out)
		}
	}
	// A recognized namespace passes through untouched.
	out, err := MarshalEnvelope("1", "urn:dslforum-org:cwmp-1-0", body{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `xmlns:cwmp="urn:dslforum-org:cwmp-1-0"`) {
		t.Errorf("recognized namespace was rewritten:\n%s", out)
	}
}
