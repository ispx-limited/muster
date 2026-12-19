package soap

import (
	"bytes"
	"encoding/xml"
	"fmt"
)

const (
	NSSOAPEnvelope = "http://schemas.xmlsoap.org/soap/envelope/"
	NSSOAPEncoding = "http://schemas.xmlsoap.org/soap/encoding/"
)

// cwmpNamespaces is the exhaustive set of known CWMP namespace URIs.
var cwmpNamespaces = map[string]bool{
	"urn:dslforum-org:cwmp-1-0": true,
	"urn:dslforum-org:cwmp-1-1": true,
	"urn:dslforum-org:cwmp-1-2": true,
	"urn:dslforum-org:cwmp-1-3": true,
	"urn:dslforum-org:cwmp-1-4": true,
}

// IsCWMPNamespace returns true if the URI is a known CWMP namespace.
func IsCWMPNamespace(uri string) bool {
	return cwmpNamespaces[uri]
}

// Envelope represents a parsed SOAP 1.1 envelope with optional Header and Body.
type Envelope struct {
	Header *Header
	Body   Body
}

// Header holds the CWMP ID from the SOAP Header.
type Header struct {
	ID            string // cwmp:ID value
	CWMPNamespace string // the CWMP namespace URI used in the header
}

// Body holds the raw inner XML of the SOAP Body for deferred dispatch.
type Body struct {
	// Method is the local name of the first child element (e.g., "Inform").
	Method string
	// CWMPNamespace is the CWMP namespace URI on the method element.
	CWMPNamespace string
	// InnerXML is the raw XML content of the first body child element.
	InnerXML []byte
	// ChildCount is the number of direct child elements in the body.
	ChildCount int
}

// CWMPNamespace returns the detected CWMP namespace URI from the envelope.
// It prefers the body's namespace (from the RPC element) over the header's.
func (e *Envelope) CWMPNamespace() string {
	if e.Body.CWMPNamespace != "" {
		return e.Body.CWMPNamespace
	}
	if e.Header != nil {
		return e.Header.CWMPNamespace
	}
	return ""
}

// Parse decodes a SOAP envelope from raw XML bytes.
// It extracts the CWMP ID from the header and captures the body's first
// child element as raw XML for later dispatch.
func Parse(data []byte) (*Envelope, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	return parseEnvelope(decoder)
}

func parseEnvelope(decoder *xml.Decoder) (*Envelope, error) {
	env := &Envelope{}
	var inHeader, inBody bool
	var headerDepth, bodyDepth int

	for {
		tok, err := decoder.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, fmt.Errorf("soap: xml decode: %w", err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Space == NSSOAPEnvelope && t.Name.Local == "Header":
				inHeader = true
				headerDepth = 1
			case t.Name.Space == NSSOAPEnvelope && t.Name.Local == "Body":
				inBody = true
				bodyDepth = 1
			case inHeader && headerDepth == 1 && IsCWMPNamespace(t.Name.Space) && t.Name.Local == "ID":
				var id string
				if err := decoder.DecodeElement(&id, &t); err != nil {
					return nil, fmt.Errorf("soap: decode cwmp:ID: %w", err)
				}
				env.Header = &Header{
					ID:            id,
					CWMPNamespace: t.Name.Space,
				}
				continue
			case inHeader:
				headerDepth++
			case inBody && bodyDepth == 1:
				env.Body.ChildCount++
				if env.Body.ChildCount == 1 {
					env.Body.Method = t.Name.Local
					env.Body.CWMPNamespace = t.Name.Space
					var inner struct {
						XMLName xml.Name
						Content []byte `xml:",innerxml"`
					}
					if err := decoder.DecodeElement(&inner, &t); err != nil {
						return nil, fmt.Errorf("soap: decode body child: %w", err)
					}
					env.Body.InnerXML = inner.Content
				} else {
					if err := decoder.Skip(); err != nil {
						return nil, fmt.Errorf("soap: skip body child: %w", err)
					}
				}
				continue
			case inBody:
				bodyDepth++
			}

		case xml.EndElement:
			switch {
			case t.Name.Space == NSSOAPEnvelope && t.Name.Local == "Header":
				inHeader = false
			case t.Name.Space == NSSOAPEnvelope && t.Name.Local == "Body":
				inBody = false
			case inHeader:
				headerDepth--
			case inBody:
				bodyDepth--
			}
		}
	}

	return env, nil
}
