package inform

import (
	"encoding/xml"
	"fmt"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// DeviceID contains CPE identity fields from the Inform request.
type DeviceID struct {
	Manufacturer string `xml:"Manufacturer"`
	OUI          string `xml:"OUI"`
	ProductClass string `xml:"ProductClass"`
	SerialNumber string `xml:"SerialNumber"`
}

// Event represents a single EventStruct from the Inform.
type Event struct {
	EventCode  string `xml:"EventCode"`
	CommandKey string `xml:"CommandKey"`
}

// ParameterValue represents a single name-value pair from the Inform ParameterList.
type ParameterValue struct {
	Name  string
	Value string
	// Type is the resolved xsi:type: namespace URI and local name.
	// Empty if the CPE did not include xsi:type.
	TypeNamespace string
	TypeLocal     string
}

// Request holds the parsed content of a CWMP Inform RPC.
type Request struct {
	DeviceID      DeviceID
	Events        []Event
	MaxEnvelopes  int
	CurrentTime   string
	RetryCount    int
	ParameterList []ParameterValue
}

// Response is the InformResponse data (MaxEnvelopes is always 1).
type Response struct {
	MaxEnvelopes int
}

// xmlInform is the XML deserialization target for the Inform body.
type xmlInform struct {
	DeviceID     DeviceID         `xml:"DeviceId"`
	Event        xmlEventList     `xml:"Event"`
	MaxEnvelopes int              `xml:"MaxEnvelopes"`
	CurrentTime  string           `xml:"CurrentTime"`
	RetryCount   int              `xml:"RetryCount"`
	ParamList    xmlParameterList `xml:"ParameterList"`
}

type xmlEventList struct {
	Events []Event `xml:"EventStruct"`
}

type xmlParameterList struct {
	Params []xmlParameterValueStruct `xml:"ParameterValueStruct"`
}

type xmlParameterValueStruct struct {
	Name  string   `xml:"Name"`
	Value xmlValue `xml:"Value"`
}

// xmlValue captures the text content and xsi:type attribute.
type xmlValue struct {
	// Matched by its local name: the parser is handed the method
	// element's content, cut from the envelope, and a CPE declares the
	// xsi prefix on the envelope, so the prefix cannot be resolved here.
	Type    string `xml:"type,attr"`
	Content string `xml:",chardata"`
}

// ParseInform parses the inner XML of a CWMP Inform body element.
// The rawBodyXML should be the InnerXML from the parsed SOAP Body.
func ParseInform(rawBodyXML []byte) (*Request, error) {
	var inf xmlInform
	// Wrap in a root element to make it valid XML for decoding.
	wrapped := append([]byte("<Inform>"), rawBodyXML...)
	wrapped = append(wrapped, []byte("</Inform>")...)
	if err := xml.Unmarshal(wrapped, &inf); err != nil {
		return nil, fmt.Errorf("inform: parse: %w", err)
	}

	req := &Request{
		DeviceID:     inf.DeviceID,
		Events:       inf.Event.Events,
		MaxEnvelopes: inf.MaxEnvelopes,
		CurrentTime:  inf.CurrentTime,
		RetryCount:   inf.RetryCount,
	}

	for _, p := range inf.ParamList.Params {
		pv := ParameterValue{
			Name:  p.Name,
			Value: p.Value.Content,
		}
		if p.Value.Type != "" {
			pv.TypeNamespace, pv.TypeLocal = soap.ResolveXSIType(p.Value.Type)
		}
		req.ParameterList = append(req.ParameterList, pv)
	}

	return req, nil
}

// MarshalInformResponse produces a complete SOAP envelope XML for an InformResponse.
// The cwmpNamespace should match the CPE's request namespace.
func MarshalInformResponse(cwmpID string, cwmpNamespace string) ([]byte, error) {
	if cwmpNamespace == "" {
		cwmpNamespace = "urn:dslforum-org:cwmp-1-2"
	}

	type xmlID struct {
		XMLName        xml.Name `xml:"cwmp:ID"`
		MustUnderstand string   `xml:"soap:mustUnderstand,attr"`
		Value          string   `xml:",chardata"`
	}
	type xmlHeader struct {
		XMLName xml.Name `xml:"soap:Header"`
		ID      xmlID
	}
	type xmlInformResp struct {
		XMLName      xml.Name `xml:"cwmp:InformResponse"`
		MaxEnvelopes int      `xml:"MaxEnvelopes"`
	}
	type xmlBody struct {
		XMLName xml.Name `xml:"soap:Body"`
		Resp    xmlInformResp
	}
	type xmlEnvelope struct {
		XMLName xml.Name `xml:"soap:Envelope"`
		NSsoap  string   `xml:"xmlns:soap,attr"`
		NScwmp  string   `xml:"xmlns:cwmp,attr"`
		Header  xmlHeader
		Body    xmlBody
	}

	env := xmlEnvelope{
		NSsoap: soap.NSSOAPEnvelope,
		NScwmp: cwmpNamespace,
		Header: xmlHeader{
			ID: xmlID{
				MustUnderstand: "1",
				Value:          cwmpID,
			},
		},
		Body: xmlBody{
			Resp: xmlInformResp{
				MaxEnvelopes: 1,
			},
		},
	}

	output, err := xml.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("inform: marshal response: %w", err)
	}

	return append([]byte(xml.Header), output...), nil
}
