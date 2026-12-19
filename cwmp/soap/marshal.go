package soap

import (
	"encoding/xml"
	"fmt"
)

// xmlEnvelopeID is the cwmp:ID header element.
type xmlEnvelopeID struct {
	XMLName        xml.Name `xml:"cwmp:ID"`
	MustUnderstand string   `xml:"soap:mustUnderstand,attr"`
	Value          string   `xml:",chardata"`
}

// xmlEnvelopeHeader is the SOAP Header wrapper.
type xmlEnvelopeHeader struct {
	XMLName xml.Name       `xml:"soap:Header"`
	ID      *xmlEnvelopeID `xml:",omitempty"`
}

// xmlEnvelopeBody wraps any inner body content as raw XML.
type xmlEnvelopeBody struct {
	XMLName xml.Name `xml:"soap:Body"`
	Inner   []byte   `xml:",innerxml"`
}

// xmlEnvelopeWrapper is the outer SOAP Envelope.
type xmlEnvelopeWrapper struct {
	XMLName xml.Name           `xml:"soap:Envelope"`
	NSsoap  string             `xml:"xmlns:soap,attr"`
	NScwmp  string             `xml:"xmlns:cwmp,attr"`
	NSxsd   string             `xml:"xmlns:xsd,attr,omitempty"`
	NSxsi   string             `xml:"xmlns:xsi,attr,omitempty"`
	NSenc   string             `xml:"xmlns:soap-enc,attr,omitempty"`
	Header  *xmlEnvelopeHeader `xml:",omitempty"`
	Body    xmlEnvelopeBody
}

// MarshalEnvelope produces a complete SOAP 1.1 envelope with the standard
// namespace declarations, a SOAP Header containing the cwmp:ID element
// (with mustUnderstand="1"), and a SOAP Body wrapping the marshaled body.
//
// The body parameter is marshaled via xml.Marshal and embedded as the
// body content. cwmpNS should match the CPE's CWMP namespace.
func MarshalEnvelope(cwmpID, cwmpNS string, body interface{}) ([]byte, error) {
	// Empty OR unrecognized falls back to a real CWMP namespace: a CPE
	// validates the declared namespace against the versions it speaks,
	// so an envelope carrying anything else is unparseable to every CPE
	// (observed live as sims rejecting ACS responses wholesale).
	if !IsCWMPNamespace(cwmpNS) {
		cwmpNS = "urn:dslforum-org:cwmp-1-2"
	}

	// Marshal the body content first.
	bodyXML, err := xml.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("soap: marshal body: %w", err)
	}

	env := xmlEnvelopeWrapper{
		NSsoap: NSSOAPEnvelope,
		NScwmp: cwmpNS,
		NSxsd:  NSXMLSchema,
		NSxsi:  NSXMLSchemaInstance,
		NSenc:  NSSOAPEncoding,
		Body: xmlEnvelopeBody{
			Inner: bodyXML,
		},
	}

	if cwmpID != "" {
		env.Header = &xmlEnvelopeHeader{
			ID: &xmlEnvelopeID{
				MustUnderstand: "1",
				Value:          cwmpID,
			},
		}
	}

	output, err := xml.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("soap: marshal envelope: %w", err)
	}

	return append([]byte(xml.Header), output...), nil
}
