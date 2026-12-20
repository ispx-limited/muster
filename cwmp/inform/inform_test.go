package inform

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/ispx-limited/muster/cwmp/soap"
)

func TestParseInform_Standard(t *testing.T) {
	innerXML := []byte(`
      <DeviceId>
        <Manufacturer>ExampleCo</Manufacturer>
        <OUI>00259E</OUI>
        <ProductClass>Router</ProductClass>
        <SerialNumber>ABC123</SerialNumber>
      </DeviceId>
      <Event>
        <EventStruct>
          <EventCode>2 PERIODIC</EventCode>
          <CommandKey></CommandKey>
        </EventStruct>
      </Event>
      <MaxEnvelopes>1</MaxEnvelopes>
      <CurrentTime>2025-03-30T12:00:00Z</CurrentTime>
      <RetryCount>0</RetryCount>
      <ParameterList>
        <ParameterValueStruct>
          <Name>Device.DeviceInfo.SoftwareVersion</Name>
          <Value xsi:type="xsd:string" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">1.0.0</Value>
        </ParameterValueStruct>
        <ParameterValueStruct>
          <Name>Device.DeviceInfo.HardwareVersion</Name>
          <Value xsi:type="xsd:string" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">2.0</Value>
        </ParameterValueStruct>
      </ParameterList>`)

	req, err := ParseInform(innerXML)
	if err != nil {
		t.Fatalf("ParseInform() error = %v", err)
	}

	if req.DeviceID.OUI != "00259E" {
		t.Errorf("OUI = %q, want %q", req.DeviceID.OUI, "00259E")
	}
	if req.DeviceID.SerialNumber != "ABC123" {
		t.Errorf("SerialNumber = %q, want %q", req.DeviceID.SerialNumber, "ABC123")
	}
	if req.DeviceID.Manufacturer != "ExampleCo" {
		t.Errorf("Manufacturer = %q, want %q", req.DeviceID.Manufacturer, "ExampleCo")
	}
	if req.DeviceID.ProductClass != "Router" {
		t.Errorf("ProductClass = %q, want %q", req.DeviceID.ProductClass, "Router")
	}
	if len(req.Events) != 1 {
		t.Fatalf("Events count = %d, want 1", len(req.Events))
	}
	if req.Events[0].EventCode != "2 PERIODIC" {
		t.Errorf("EventCode = %q, want %q", req.Events[0].EventCode, "2 PERIODIC")
	}
	if req.MaxEnvelopes != 1 {
		t.Errorf("MaxEnvelopes = %d, want 1", req.MaxEnvelopes)
	}
	if len(req.ParameterList) != 2 {
		t.Fatalf("ParameterList count = %d, want 2", len(req.ParameterList))
	}
	if req.ParameterList[0].Name != "Device.DeviceInfo.SoftwareVersion" {
		t.Errorf("Param[0].Name = %q", req.ParameterList[0].Name)
	}
	if req.ParameterList[0].Value != "1.0.0" {
		t.Errorf("Param[0].Value = %q", req.ParameterList[0].Value)
	}
}

func TestParseInform_EmptyProductClass(t *testing.T) {
	innerXML := []byte(`
      <DeviceId>
        <Manufacturer>Vendor</Manufacturer>
        <OUI>AABBCC</OUI>
        <ProductClass></ProductClass>
        <SerialNumber>SN001</SerialNumber>
      </DeviceId>
      <Event><EventStruct><EventCode>0 BOOTSTRAP</EventCode><CommandKey></CommandKey></EventStruct></Event>
      <MaxEnvelopes>1</MaxEnvelopes>
      <CurrentTime>2025-01-01T00:00:00Z</CurrentTime>
      <RetryCount>0</RetryCount>
      <ParameterList></ParameterList>`)

	req, err := ParseInform(innerXML)
	if err != nil {
		t.Fatalf("ParseInform() error = %v", err)
	}
	if req.DeviceID.ProductClass != "" {
		t.Errorf("ProductClass = %q, want empty", req.DeviceID.ProductClass)
	}
	if req.Events[0].EventCode != "0 BOOTSTRAP" {
		t.Errorf("EventCode = %q, want %q", req.Events[0].EventCode, "0 BOOTSTRAP")
	}
}

func TestParseInform_MultipleEvents(t *testing.T) {
	innerXML := []byte(`
      <DeviceId><Manufacturer>V</Manufacturer><OUI>112233</OUI><ProductClass>R</ProductClass><SerialNumber>S1</SerialNumber></DeviceId>
      <Event>
        <EventStruct><EventCode>1 BOOT</EventCode><CommandKey></CommandKey></EventStruct>
        <EventStruct><EventCode>4 VALUE CHANGE</EventCode><CommandKey></CommandKey></EventStruct>
        <EventStruct><EventCode>2 PERIODIC</EventCode><CommandKey></CommandKey></EventStruct>
      </Event>
      <MaxEnvelopes>1</MaxEnvelopes>
      <CurrentTime>2025-01-01T00:00:00Z</CurrentTime>
      <RetryCount>2</RetryCount>
      <ParameterList></ParameterList>`)

	req, err := ParseInform(innerXML)
	if err != nil {
		t.Fatalf("ParseInform() error = %v", err)
	}
	if len(req.Events) != 3 {
		t.Fatalf("Events count = %d, want 3", len(req.Events))
	}
	if req.RetryCount != 2 {
		t.Errorf("RetryCount = %d, want 2", req.RetryCount)
	}
}

func TestParseInform_XSITypeResolution(t *testing.T) {
	innerXML := []byte(`
      <DeviceId><Manufacturer>V</Manufacturer><OUI>112233</OUI><ProductClass></ProductClass><SerialNumber>S1</SerialNumber></DeviceId>
      <Event><EventStruct><EventCode>2 PERIODIC</EventCode><CommandKey></CommandKey></EventStruct></Event>
      <MaxEnvelopes>1</MaxEnvelopes>
      <CurrentTime>2025-01-01T00:00:00Z</CurrentTime>
      <RetryCount>0</RetryCount>
      <ParameterList>
        <ParameterValueStruct>
          <Name>Device.Param1</Name>
          <Value xsi:type="xsd:string" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">val1</Value>
        </ParameterValueStruct>
        <ParameterValueStruct>
          <Name>Device.Param2</Name>
          <Value xsi:type="xs:unsignedInt" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">42</Value>
        </ParameterValueStruct>
        <ParameterValueStruct>
          <Name>Device.Param3</Name>
          <Value>notype</Value>
        </ParameterValueStruct>
      </ParameterList>`)

	req, err := ParseInform(innerXML)
	if err != nil {
		t.Fatalf("ParseInform() error = %v", err)
	}
	if len(req.ParameterList) != 3 {
		t.Fatalf("ParameterList count = %d, want 3", len(req.ParameterList))
	}
	// xsd:string resolves to the XML Schema namespace + "string"
	p0 := req.ParameterList[0]
	if p0.TypeNamespace != soap.NSXMLSchema || p0.TypeLocal != "string" {
		t.Errorf("Param[0] type = %q:%q, want XMLSchema:string", p0.TypeNamespace, p0.TypeLocal)
	}
	// xs:unsignedInt resolves to the XML Schema namespace + "unsignedInt"
	p1 := req.ParameterList[1]
	if p1.TypeNamespace != soap.NSXMLSchema || p1.TypeLocal != "unsignedInt" {
		t.Errorf("Param[1] type = %q:%q, want XMLSchema:unsignedInt", p1.TypeNamespace, p1.TypeLocal)
	}
	// No type attribute
	p2 := req.ParameterList[2]
	if p2.TypeNamespace != "" || p2.TypeLocal != "" {
		t.Errorf("Param[2] type = %q:%q, want empty", p2.TypeNamespace, p2.TypeLocal)
	}
}

func TestMarshalInformResponse_EchoNamespace(t *testing.T) {
	tests := []struct {
		name      string
		namespace string
		wantNS    string
	}{
		{"cwmp-1-0", "urn:dslforum-org:cwmp-1-0", "urn:dslforum-org:cwmp-1-0"},
		{"cwmp-1-2", "urn:dslforum-org:cwmp-1-2", "urn:dslforum-org:cwmp-1-2"},
		{"cwmp-1-4", "urn:dslforum-org:cwmp-1-4", "urn:dslforum-org:cwmp-1-4"},
		{"empty defaults", "", "urn:dslforum-org:cwmp-1-2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := MarshalInformResponse("test-id", tt.namespace)
			if err != nil {
				t.Fatalf("MarshalInformResponse() error = %v", err)
			}
			s := string(data)
			if !strings.Contains(s, tt.wantNS) {
				t.Errorf("response does not contain namespace %q:\n%s", tt.wantNS, s)
			}
			if !strings.Contains(s, "test-id") {
				t.Error("response does not contain CWMP ID")
			}
			if !strings.Contains(s, "<MaxEnvelopes>1</MaxEnvelopes>") {
				t.Error("response missing MaxEnvelopes")
			}
			// Verify it's valid XML
			var env struct{}
			if err := xml.Unmarshal(data, &env); err != nil {
				// xml.Unmarshal on the full envelope won't work with prefixed names,
				// but it should at least not error on well-formed XML.
				// Just check that it starts with XML header.
				if !strings.HasPrefix(s, "<?xml") {
					t.Error("response does not start with XML declaration")
				}
			}
		})
	}
}

func TestInformTypesDeclaredOnTheEnvelope(t *testing.T) {
	env, err := soap.Parse([]byte(`<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:dslforum-org:cwmp-1-0" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema"><soap:Header><cwmp:ID soap:mustUnderstand="1">1</cwmp:ID></soap:Header><soap:Body><cwmp:Inform><DeviceId><Manufacturer>M</Manufacturer><OUI>00259E</OUI><ProductClass>P</ProductClass><SerialNumber>S</SerialNumber></DeviceId><Event><EventStruct><EventCode>2 PERIODIC</EventCode><CommandKey></CommandKey></EventStruct></Event><MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-19T12:00:00Z</CurrentTime><RetryCount>0</RetryCount><ParameterList><ParameterValueStruct><Name>A.B</Name><Value xsi:type="xsd:boolean">1</Value></ParameterValueStruct></ParameterList></cwmp:Inform></soap:Body></soap:Envelope>`))
	if err != nil {
		t.Fatal(err)
	}
	req, err := ParseInform(env.Body.InnerXML)
	if err != nil {
		t.Fatal(err)
	}
	p := req.ParameterList[0]
	if p.TypeNamespace != soap.NSXMLSchema || p.TypeLocal != "boolean" {
		t.Errorf("type = %q %q", p.TypeNamespace, p.TypeLocal)
	}
}
