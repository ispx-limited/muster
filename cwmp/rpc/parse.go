package rpc

import (
	"encoding/xml"
	"fmt"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// xmlGPVResponse is the XML deserialization target for GetParameterValuesResponse.
type xmlGPVResponse struct {
	ParamList xmlParamListIn `xml:"ParameterList"`
}

type xmlParamListIn struct {
	Params []xmlParamValueStructIn `xml:"ParameterValueStruct"`
}

type xmlParamValueStructIn struct {
	Name  string     `xml:"Name"`
	Value xmlValueIn `xml:"Value"`
}

type xmlValueIn struct {
	// Matched by its local name: the parser is handed the method
	// element's content, cut from the envelope, and a CPE declares the
	// xsi prefix on the envelope, so the prefix cannot be resolved here.
	Type    string `xml:"type,attr"`
	Content string `xml:",chardata"`
}

// xmlSPVResponse is the XML deserialization target for SetParameterValuesResponse.
type xmlSPVResponse struct {
	Status int `xml:"Status"`
}

// ParseGetParameterValuesResponse parses the inner XML of a GetParameterValuesResponse.
func ParseGetParameterValuesResponse(innerXML []byte) (*GetParameterValuesResponse, error) {
	params, err := ParseParameterValues(innerXML, func(name, value, typ string) ParameterValue {
		return ParameterValue{Name: name, Value: value, Type: typ}
	})
	if err != nil {
		return nil, err
	}
	return &GetParameterValuesResponse{Parameters: params}, nil
}

// ParseParameterValues is ParseGetParameterValuesResponse into a host's
// own parameter type: mk makes one from each value's name, value and
// xsd type ("xsd:" and the local name for an XML Schema type, as the
// CPE wrote it otherwise). A host that carries more on a parameter than
// the wire does reads the response in one pass, rather than copying it
// out of ParameterValue.
func ParseParameterValues[T any](innerXML []byte, mk func(name, value, typ string) T) ([]T, error) {
	wrapped := append([]byte("<GetParameterValuesResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</GetParameterValuesResponse>")...)

	var raw xmlGPVResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse GPV response: %w", err)
	}

	out := make([]T, len(raw.ParamList.Params))
	for i, p := range raw.ParamList.Params {
		typ := p.Value.Type
		if typ != "" {
			if ns, local := soap.ResolveXSIType(typ); ns == soap.NSXMLSchema {
				typ = "xsd:" + local
			}
		}
		out[i] = mk(p.Name, p.Value.Content, typ)
	}
	return out, nil
}

// ParseSetParameterValuesResponse parses the inner XML of a SetParameterValuesResponse.
func ParseSetParameterValuesResponse(innerXML []byte) (*SetParameterValuesResponse, error) {
	wrapped := append([]byte("<SetParameterValuesResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</SetParameterValuesResponse>")...)

	var raw xmlSPVResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse SPV response: %w", err)
	}

	// TR-069 Table 13: Status is int[0:1]: 0 applied, 1 applied once the CPE reboots.
	if raw.Status < 0 || raw.Status > 1 {
		return nil, fmt.Errorf("rpc: parse SPV response: invalid status %d (expected 0 or 1)", raw.Status)
	}

	return &SetParameterValuesResponse{Status: raw.Status}, nil
}

// ParseRebootResponse parses the inner XML of a RebootResponse.
// RebootResponse is empty; this validates the XML is well-formed.
func ParseRebootResponse(innerXML []byte) (*RebootResponse, error) {
	wrapped := append([]byte("<RebootResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</RebootResponse>")...)

	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse Reboot response: %w", err)
	}
	return &RebootResponse{}, nil
}

// xmlGPNResponse is the XML deserialization target for GetParameterNamesResponse.
type xmlGPNResponse struct {
	ParamList xmlParameterInfoList `xml:"ParameterList"`
}

type xmlParameterInfoList struct {
	Params []xmlParameterInfoStruct `xml:"ParameterInfoStruct"`
}

type xmlParameterInfoStruct struct {
	Name     string  `xml:"Name"`
	Writable xsdBool `xml:"Writable"` // handles "0"/"1"/"true"/"false"
}

// ParseGetParameterNamesResponse parses the inner XML of a GetParameterNamesResponse.
func ParseGetParameterNamesResponse(innerXML []byte) (*GetParameterNamesResponse, error) {
	wrapped := append([]byte("<GetParameterNamesResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</GetParameterNamesResponse>")...)

	var raw xmlGPNResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse GPN response: %w", err)
	}

	resp := &GetParameterNamesResponse{
		ParameterList: make([]ParameterInfoStruct, len(raw.ParamList.Params)),
	}
	for i, p := range raw.ParamList.Params {
		resp.ParameterList[i] = ParameterInfoStruct{
			Name:     p.Name,
			Writable: bool(p.Writable),
		}
	}
	return resp, nil
}

// xmlDownloadResponse is the XML deserialization target for DownloadResponse.
type xmlDownloadResponse struct {
	Status       int    `xml:"Status"`
	StartTime    string `xml:"StartTime"`
	CompleteTime string `xml:"CompleteTime"`
}

// ParseDownloadResponse parses the inner XML of a DownloadResponse.
func ParseDownloadResponse(innerXML []byte) (*DownloadResponse, error) {
	wrapped := append([]byte("<DownloadResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</DownloadResponse>")...)

	var raw xmlDownloadResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse Download response: %w", err)
	}

	return &DownloadResponse{
		Status:       raw.Status,
		StartTime:    raw.StartTime,
		CompleteTime: raw.CompleteTime,
	}, nil
}

// xmlUploadResponse is the XML deserialization target for UploadResponse.
type xmlUploadResponse struct {
	Status       int    `xml:"Status"`
	StartTime    string `xml:"StartTime"`
	CompleteTime string `xml:"CompleteTime"`
}

// ParseUploadResponse parses the inner XML of an UploadResponse.
func ParseUploadResponse(innerXML []byte) (*UploadResponse, error) {
	wrapped := append([]byte("<UploadResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</UploadResponse>")...)

	var raw xmlUploadResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse Upload response: %w", err)
	}

	return &UploadResponse{
		Status:       raw.Status,
		StartTime:    raw.StartTime,
		CompleteTime: raw.CompleteTime,
	}, nil
}

// ParseFactoryResetResponse parses the inner XML of a FactoryResetResponse.
func ParseFactoryResetResponse(innerXML []byte) (*FactoryResetResponse, error) {
	wrapped := append([]byte("<FactoryResetResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</FactoryResetResponse>")...)

	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse FactoryReset response: %w", err)
	}
	return &FactoryResetResponse{}, nil
}

// xmlAddObjectResponse is the XML deserialization target for AddObjectResponse.
type xmlAddObjectResponse struct {
	InstanceNumber int `xml:"InstanceNumber"`
	Status         int `xml:"Status"`
}

// ParseAddObjectResponse parses the inner XML of an AddObjectResponse.
func ParseAddObjectResponse(innerXML []byte) (*AddObjectResponse, error) {
	wrapped := append([]byte("<AddObjectResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</AddObjectResponse>")...)

	var raw xmlAddObjectResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse AddObject response: %w", err)
	}
	// TR-069 A.3.2.6: InstanceNumber is unsignedInt[1:]; Status int[0:1].
	if raw.InstanceNumber < 1 {
		return nil, fmt.Errorf("rpc: parse AddObject response: invalid instance number %d", raw.InstanceNumber)
	}
	if raw.Status < 0 || raw.Status > 1 {
		return nil, fmt.Errorf("rpc: parse AddObject response: invalid status %d (expected 0 or 1)", raw.Status)
	}
	return &AddObjectResponse{InstanceNumber: raw.InstanceNumber, Status: raw.Status}, nil
}

// ParseDeleteObjectResponse parses the inner XML of a DeleteObjectResponse.
func ParseDeleteObjectResponse(innerXML []byte) (*DeleteObjectResponse, error) {
	wrapped := append([]byte("<DeleteObjectResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</DeleteObjectResponse>")...)

	var raw struct {
		Status int `xml:"Status"`
	}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse DeleteObject response: %w", err)
	}
	if raw.Status < 0 || raw.Status > 1 {
		return nil, fmt.Errorf("rpc: parse DeleteObject response: invalid status %d (expected 0 or 1)", raw.Status)
	}
	return &DeleteObjectResponse{Status: raw.Status}, nil
}

// xmlGPAResponse is the XML deserialization target for GetParameterAttributesResponse.
type xmlGPAResponse struct {
	ParamList xmlParameterAttributeList `xml:"ParameterList"`
}

type xmlParameterAttributeList struct {
	Params []xmlParameterAttributeStruct `xml:"ParameterAttributeStruct"`
}

type xmlParameterAttributeStruct struct {
	Name         string          `xml:"Name"`
	Notification int             `xml:"Notification"`
	AccessList   xmlAccessListIn `xml:"AccessList"`
}

type xmlAccessListIn struct {
	Entries []string `xml:"string"`
}

// ParseGetParameterAttributesResponse parses the inner XML of a GetParameterAttributesResponse.
func ParseGetParameterAttributesResponse(innerXML []byte) (*GetParameterAttributesResponse, error) {
	wrapped := append([]byte("<GetParameterAttributesResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</GetParameterAttributesResponse>")...)

	var raw xmlGPAResponse
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse GPA response: %w", err)
	}
	resp := &GetParameterAttributesResponse{
		Parameters: make([]ParameterAttribute, len(raw.ParamList.Params)),
	}
	for i, p := range raw.ParamList.Params {
		resp.Parameters[i] = ParameterAttribute{
			Name:         p.Name,
			Notification: p.Notification,
			AccessList:   p.AccessList.Entries,
		}
	}
	return resp, nil
}

// ParseSetParameterAttributesResponse parses the inner XML of a
// SetParameterAttributesResponse. Empty; validates well-formedness.
func ParseSetParameterAttributesResponse(innerXML []byte) (*SetParameterAttributesResponse, error) {
	wrapped := append([]byte("<SetParameterAttributesResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</SetParameterAttributesResponse>")...)

	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse SetParameterAttributes response: %w", err)
	}
	return &SetParameterAttributesResponse{}, nil
}
