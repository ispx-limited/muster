package soap

import (
	"strings"
	"testing"
)

func TestMarshalFault_MethodNotSupported(t *testing.T) {
	data, err := MarshalFault("id-1", "urn:dslforum-org:cwmp-1-2", FaultMethodNotSupported, "")
	if err != nil {
		t.Fatalf("MarshalFault() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "<FaultCode>8000</FaultCode>") {
		t.Error("missing fault code 8000")
	}
	if !strings.Contains(s, "<FaultString>Method not supported</FaultString>") {
		t.Error("missing fault string")
	}
	if !strings.Contains(s, "<faultcode>Client</faultcode>") {
		t.Error("SOAP faultcode should be Client for 8000 (fault source is the caller's message)")
	}
	if !strings.Contains(s, "<faultstring>CWMP fault</faultstring>") {
		t.Error("missing SOAP faultstring 'CWMP fault'")
	}
	if !strings.Contains(s, "id-1") {
		t.Error("missing CWMP ID in header")
	}
}

func TestMarshalFault_InvalidArguments(t *testing.T) {
	data, err := MarshalFault("id-2", "urn:dslforum-org:cwmp-1-0", FaultInvalidArguments, "Missing OUI")
	if err != nil {
		t.Fatalf("MarshalFault() error = %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "<faultcode>Client</faultcode>") {
		t.Error("SOAP faultcode should be Client for 8003")
	}
	if !strings.Contains(s, "<FaultCode>8003</FaultCode>") {
		t.Error("missing fault code 8003")
	}
	if !strings.Contains(s, "Missing OUI") {
		t.Error("missing custom fault string")
	}
	if !strings.Contains(s, "cwmp-1-0") {
		t.Error("should use provided namespace cwmp-1-0")
	}
}

func TestMarshalFault_NoID(t *testing.T) {
	data, err := MarshalFault("", "urn:dslforum-org:cwmp-1-2", FaultInternalError, "")
	if err != nil {
		t.Fatalf("MarshalFault() error = %v", err)
	}
	s := string(data)
	if strings.Contains(s, "mustUnderstand") {
		t.Error("should not include header ID when cwmpID is empty")
	}
	if !strings.Contains(s, "<FaultCode>8002</FaultCode>") {
		t.Error("missing fault code 8002")
	}
}

func TestMarshalFault_DefaultNamespace(t *testing.T) {
	data, err := MarshalFault("id", "", FaultInternalError, "")
	if err != nil {
		t.Fatalf("MarshalFault() error = %v", err)
	}
	if !strings.Contains(string(data), "cwmp-1-2") {
		t.Error("should default to cwmp-1-2 when namespace is empty")
	}
}

func TestMarshalFault_XMLDeclaration(t *testing.T) {
	data, err := MarshalFault("id", "urn:dslforum-org:cwmp-1-2", FaultInternalError, "")
	if err != nil {
		t.Fatalf("MarshalFault() error = %v", err)
	}
	if !strings.HasPrefix(string(data), "<?xml") {
		t.Error("output should start with XML declaration")
	}
}

func TestParseFault_Basic(t *testing.T) {
	// Inner XML of <soap:Fault>, including SOAP-level faultcode/faultstring
	// and the nested <detail><cwmp:Fault> with the CWMP fault data.
	innerXML := []byte(`
		<faultcode>Client</faultcode>
		<faultstring>CWMP fault</faultstring>
		<detail>
			<cwmp:Fault xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
				<FaultCode>9005</FaultCode>
				<FaultString>Invalid parameter name</FaultString>
			</cwmp:Fault>
		</detail>
	`)
	f, err := ParseFault(innerXML)
	if err != nil {
		t.Fatalf("ParseFault() error = %v", err)
	}
	if f.FaultCode != 9005 {
		t.Errorf("FaultCode = %d, want 9005", f.FaultCode)
	}
	if f.FaultString != "Invalid parameter name" {
		t.Errorf("FaultString = %q", f.FaultString)
	}
	if len(f.SetParameterValuesFaults) != 0 {
		t.Errorf("expected no SPV faults, got %d", len(f.SetParameterValuesFaults))
	}
}

func TestParseFault_WithSetParameterValuesFaults(t *testing.T) {
	innerXML := []byte(`
		<faultcode>Client</faultcode>
		<faultstring>CWMP fault</faultstring>
		<detail>
			<cwmp:Fault xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
				<FaultCode>9003</FaultCode>
				<FaultString>Invalid arguments</FaultString>
				<SetParameterValuesFault>
					<ParameterName>Device.Bogus</ParameterName>
					<FaultCode>9005</FaultCode>
					<FaultString>Invalid parameter name</FaultString>
				</SetParameterValuesFault>
				<SetParameterValuesFault>
					<ParameterName>Device.ReadOnly</ParameterName>
					<FaultCode>9008</FaultCode>
					<FaultString>Attempt to set a non-writable parameter</FaultString>
				</SetParameterValuesFault>
			</cwmp:Fault>
		</detail>
	`)
	f, err := ParseFault(innerXML)
	if err != nil {
		t.Fatalf("ParseFault() error = %v", err)
	}
	if f.FaultCode != 9003 {
		t.Errorf("FaultCode = %d, want 9003", f.FaultCode)
	}
	if len(f.SetParameterValuesFaults) != 2 {
		t.Fatalf("SPV faults = %d, want 2", len(f.SetParameterValuesFaults))
	}
	if f.SetParameterValuesFaults[0].ParameterName != "Device.Bogus" {
		t.Errorf("SPV[0].ParameterName = %q", f.SetParameterValuesFaults[0].ParameterName)
	}
	if f.SetParameterValuesFaults[1].FaultCode != 9008 {
		t.Errorf("SPV[1].FaultCode = %d", f.SetParameterValuesFaults[1].FaultCode)
	}
}

func TestParseFault_MissingFaultString(t *testing.T) {
	innerXML := []byte(`
		<faultcode>Server</faultcode>
		<faultstring>CWMP fault</faultstring>
		<detail>
			<cwmp:Fault xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
				<FaultCode>9002</FaultCode>
			</cwmp:Fault>
		</detail>
	`)
	f, err := ParseFault(innerXML)
	if err != nil {
		t.Fatalf("ParseFault() error = %v", err)
	}
	if f.FaultCode != 9002 {
		t.Errorf("FaultCode = %d, want 9002", f.FaultCode)
	}
	if f.FaultString != "" {
		t.Errorf("FaultString = %q, want empty", f.FaultString)
	}
}

// TestMarshalFault_UnrecognizedNamespaceFallsBack mirrors the
// MarshalEnvelope guard for the fault path.
func TestMarshalFault_UnrecognizedNamespaceFallsBack(t *testing.T) {
	for _, ns := range []string{"", "urn:not-a-cwmp-namespace"} {
		out, err := MarshalFault("1", ns, FaultInvalidArguments, "")
		if err != nil {
			t.Fatalf("ns %q: %v", ns, err)
		}
		if !strings.Contains(string(out), `xmlns:cwmp="urn:dslforum-org:cwmp-1-2"`) {
			t.Errorf("ns %q: fault envelope did not fall back to cwmp-1-2:\n%s", ns, out)
		}
	}
}
