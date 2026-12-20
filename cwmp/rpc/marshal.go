package rpc

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// xmlGetParameterValues is the XML marshaling target for GetParameterValues.
type xmlGetParameterValues struct {
	XMLName        xml.Name             `xml:"cwmp:GetParameterValues"`
	ParameterNames xmlParameterNameList `xml:"ParameterNames"`
}

type xmlParameterNameList struct {
	ArrayType string   `xml:"soap-enc:arrayType,attr"`
	Names     []string `xml:"string"`
}

// xmlSetParameterValues is the XML marshaling target for SetParameterValues.
type xmlSetParameterValues struct {
	XMLName      xml.Name                    `xml:"cwmp:SetParameterValues"`
	ParamList    xmlParameterValueStructList `xml:"ParameterList"`
	ParameterKey string                      `xml:"ParameterKey"`
}

type xmlParameterValueStructList struct {
	ArrayType string                       `xml:"soap-enc:arrayType,attr"`
	Params    []xmlParameterValueStructOut `xml:"ParameterValueStruct"`
}

type xmlParameterValueStructOut struct {
	Name  string      `xml:"Name"`
	Value xmlValueOut `xml:"Value"`
}

type xmlValueOut struct {
	Type  string `xml:"xsi:type,attr"` // TR-069: anySimpleType MUST include xsi:type
	Value string `xml:",chardata"`
}

// xmlReboot is the XML marshaling target for Reboot.
type xmlReboot struct {
	XMLName    xml.Name `xml:"cwmp:Reboot"`
	CommandKey string   `xml:"CommandKey"`
}

// MarshalGetParameterValues produces a SOAP envelope for a GetParameterValues RPC.
func MarshalGetParameterValues(cwmpID, cwmpNS string, req *GetParameterValuesRequest) ([]byte, error) {
	body := xmlGetParameterValues{
		ParameterNames: xmlParameterNameList{
			ArrayType: fmt.Sprintf("xsd:string[%d]", len(req.ParameterNames)),
			Names:     req.ParameterNames,
		},
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// MarshalSetParameterValues produces a SOAP envelope for a SetParameterValues RPC.
func MarshalSetParameterValues(cwmpID, cwmpNS string, req *SetParameterValuesRequest) ([]byte, error) {
	return MarshalSetParameterValuesOf(cwmpID, cwmpNS, req.Parameters, func(p *ParameterValue) (string, string, string) {
		return p.Name, p.Value, p.Type
	}, req.ParameterKey)
}

// MarshalSetParameterValuesOf is MarshalSetParameterValues over a host's
// own parameter type: get reads each one's name, value and xsd type. A
// host that carries more on a parameter than the wire does marshals its
// own slice with it, rather than copying it into ParameterValue first.
func MarshalSetParameterValuesOf[T any](cwmpID, cwmpNS string, params []T, get func(*T) (name, value, typ string), parameterKey string) ([]byte, error) {
	out := make([]xmlParameterValueStructOut, len(params))
	for i := range params {
		name, value, typ := get(&params[i])
		out[i] = xmlParameterValueStructOut{
			Name: name,
			Value: xmlValueOut{
				Type:  typ,
				Value: value,
			},
		}
	}
	body := xmlSetParameterValues{
		ParamList: xmlParameterValueStructList{
			ArrayType: fmt.Sprintf("cwmp:ParameterValueStruct[%d]", len(params)),
			Params:    out,
		},
		ParameterKey: parameterKey,
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// MarshalReboot produces a SOAP envelope for a Reboot RPC.
func MarshalReboot(cwmpID, cwmpNS string, req *RebootRequest) ([]byte, error) {
	body := xmlReboot{
		CommandKey: req.CommandKey,
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlGetParameterNames is the XML marshaling target for GetParameterNames.
// Simple elements (not array-wrapped like GPV).
type xmlGetParameterNames struct {
	XMLName       xml.Name `xml:"cwmp:GetParameterNames"`
	ParameterPath string   `xml:"ParameterPath"`
	NextLevel     xsdBool  `xml:"NextLevel"`
}

// MarshalGetParameterNames produces a SOAP envelope for a GetParameterNames RPC.
func MarshalGetParameterNames(cwmpID, cwmpNS string, req *GetParameterNamesRequest) ([]byte, error) {
	body := xmlGetParameterNames{
		ParameterPath: req.ParameterPath,
		NextLevel:     xsdBool(req.NextLevel),
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlDownload is the XML marshaling target for Download.
type xmlDownload struct {
	XMLName        xml.Name `xml:"cwmp:Download"`
	CommandKey     string   `xml:"CommandKey"`
	FileType       string   `xml:"FileType"`
	URL            string   `xml:"URL"`
	Username       string   `xml:"Username"`
	Password       string   `xml:"Password"`
	FileSize       int      `xml:"FileSize"`
	TargetFileName string   `xml:"TargetFileName"`
	DelaySeconds   int      `xml:"DelaySeconds"`
	SuccessURL     string   `xml:"SuccessURL"`
	FailureURL     string   `xml:"FailureURL"`
}

// MarshalDownload produces a SOAP envelope for a Download RPC.
func MarshalDownload(cwmpID, cwmpNS string, req *DownloadRequest) ([]byte, error) {
	body := xmlDownload{
		CommandKey:     req.CommandKey,
		FileType:       req.FileType,
		URL:            req.URL,
		Username:       req.Username,
		Password:       req.Password,
		FileSize:       req.FileSize,
		TargetFileName: req.TargetFileName,
		DelaySeconds:   req.DelaySeconds,
		SuccessURL:     req.SuccessURL,
		FailureURL:     req.FailureURL,
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlUpload is the XML marshaling target for Upload.
type xmlUpload struct {
	XMLName      xml.Name `xml:"cwmp:Upload"`
	CommandKey   string   `xml:"CommandKey"`
	FileType     string   `xml:"FileType"`
	URL          string   `xml:"URL"`
	Username     string   `xml:"Username"`
	Password     string   `xml:"Password"`
	DelaySeconds int      `xml:"DelaySeconds"`
}

// MarshalUpload produces a SOAP envelope for an Upload RPC.
func MarshalUpload(cwmpID, cwmpNS string, req *UploadRequest) ([]byte, error) {
	body := xmlUpload{
		CommandKey:   req.CommandKey,
		FileType:     req.FileType,
		URL:          req.URL,
		Username:     req.Username,
		Password:     req.Password,
		DelaySeconds: req.DelaySeconds,
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlFactoryReset is the XML marshaling target for FactoryReset.
type xmlFactoryReset struct {
	XMLName xml.Name `xml:"cwmp:FactoryReset"`
}

// MarshalFactoryReset produces a SOAP envelope for a FactoryReset RPC.
func MarshalFactoryReset(cwmpID, cwmpNS string, _ *FactoryResetRequest) ([]byte, error) {
	body := xmlFactoryReset{}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlAddObject is the XML marshaling target for AddObject.
type xmlAddObject struct {
	XMLName      xml.Name `xml:"cwmp:AddObject"`
	ObjectName   string   `xml:"ObjectName"`
	ParameterKey string   `xml:"ParameterKey"`
}

// MarshalAddObject produces a SOAP envelope for an AddObject RPC.
func MarshalAddObject(cwmpID, cwmpNS string, req *AddObjectRequest) ([]byte, error) {
	if err := validateObjectPath(req.ObjectName); err != nil {
		return nil, fmt.Errorf("AddObject: %w", err)
	}
	body := xmlAddObject{
		ObjectName:   req.ObjectName,
		ParameterKey: req.ParameterKey,
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlDeleteObject is the XML marshaling target for DeleteObject.
type xmlDeleteObject struct {
	XMLName      xml.Name `xml:"cwmp:DeleteObject"`
	ObjectName   string   `xml:"ObjectName"`
	ParameterKey string   `xml:"ParameterKey"`
}

// MarshalDeleteObject produces a SOAP envelope for a DeleteObject RPC.
func MarshalDeleteObject(cwmpID, cwmpNS string, req *DeleteObjectRequest) ([]byte, error) {
	if err := validateObjectPath(req.ObjectName); err != nil {
		return nil, fmt.Errorf("DeleteObject: %w", err)
	}
	body := xmlDeleteObject{
		ObjectName:   req.ObjectName,
		ParameterKey: req.ParameterKey,
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// validateObjectPath enforces the shape both object RPCs share:
// non-empty, ending in ".".
func validateObjectPath(path string) error {
	if path == "" {
		return fmt.Errorf("empty object path")
	}
	if !strings.HasSuffix(path, ".") {
		return fmt.Errorf("object path %q must end with %q", path, ".")
	}
	return nil
}

// xmlGetParameterAttributes is the XML marshaling target for GetParameterAttributes.
type xmlGetParameterAttributes struct {
	XMLName        xml.Name             `xml:"cwmp:GetParameterAttributes"`
	ParameterNames xmlParameterNameList `xml:"ParameterNames"`
}

// MarshalGetParameterAttributes produces a SOAP envelope for a GetParameterAttributes RPC.
func MarshalGetParameterAttributes(cwmpID, cwmpNS string, req *GetParameterAttributesRequest) ([]byte, error) {
	if len(req.ParameterNames) == 0 {
		return nil, fmt.Errorf("GetParameterAttributes: parameter_names is empty")
	}
	body := xmlGetParameterAttributes{
		ParameterNames: xmlParameterNameList{
			ArrayType: fmt.Sprintf("xsd:string[%d]", len(req.ParameterNames)),
			Names:     req.ParameterNames,
		},
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}

// xmlSetParameterAttributes is the XML marshaling target for SetParameterAttributes.
type xmlSetParameterAttributes struct {
	XMLName   xml.Name                        `xml:"cwmp:SetParameterAttributes"`
	ParamList xmlSetParameterAttributesStList `xml:"ParameterList"`
}

type xmlSetParameterAttributesStList struct {
	ArrayType string                           `xml:"soap-enc:arrayType,attr"`
	Params    []xmlSetParameterAttributeStruct `xml:"SetParameterAttributesStruct"`
}

type xmlSetParameterAttributeStruct struct {
	Name               string           `xml:"Name"`
	NotificationChange xsdBool          `xml:"NotificationChange"`
	Notification       int              `xml:"Notification"`
	AccessListChange   xsdBool          `xml:"AccessListChange"`
	AccessList         xmlAccessListOut `xml:"AccessList"`
}

type xmlAccessListOut struct {
	ArrayType string   `xml:"soap-enc:arrayType,attr"`
	Entries   []string `xml:"string"`
}

// MarshalSetParameterAttributes produces a SOAP envelope for a SetParameterAttributes RPC.
func MarshalSetParameterAttributes(cwmpID, cwmpNS string, req *SetParameterAttributesRequest) ([]byte, error) {
	if len(req.Parameters) == 0 {
		return nil, fmt.Errorf("SetParameterAttributes: parameters is empty")
	}
	params := make([]xmlSetParameterAttributeStruct, len(req.Parameters))
	for i, p := range req.Parameters {
		// TR-069 Table 20: Notification is int[0:6]; 3-6 are the
		// Amendment 4 forced variants a CPE may reject with 9003.
		if p.Notification < 0 || p.Notification > 6 {
			return nil, fmt.Errorf("SetParameterAttributes: notification %d out of range [0,6] for %q", p.Notification, p.Name)
		}
		params[i] = xmlSetParameterAttributeStruct{
			Name:               p.Name,
			NotificationChange: xsdBool(p.NotificationChange),
			Notification:       p.Notification,
			AccessListChange:   xsdBool(p.AccessListChange),
			AccessList: xmlAccessListOut{
				ArrayType: fmt.Sprintf("xsd:string[%d]", len(p.AccessList)),
				Entries:   p.AccessList,
			},
		}
	}
	body := xmlSetParameterAttributes{
		ParamList: xmlSetParameterAttributesStList{
			ArrayType: fmt.Sprintf("cwmp:SetParameterAttributesStruct[%d]", len(req.Parameters)),
			Params:    params,
		},
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, body)
}
