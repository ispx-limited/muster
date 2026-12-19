package rpc

import (
	"encoding/xml"
	"fmt"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// TransferComplete is the CPE to ACS report that a previously requested
// Download/Upload finished (TR-069 A.3.3.2, REQUIRED of every ACS).
// The CPE retries it in every session until the ACS acknowledges with
// TransferCompleteResponse. FaultCode 0 means success; non-zero uses
// the CPE fault range (9010 Download failure, etc.).
type TransferComplete struct {
	CommandKey   string
	FaultCode    int
	FaultString  string
	StartTime    string
	CompleteTime string
}

type xmlTransferCompleteFault struct {
	FaultCode   int    `xml:"FaultCode"`
	FaultString string `xml:"FaultString"`
}

type xmlTransferComplete struct {
	CommandKey   string                    `xml:"CommandKey"`
	Fault        *xmlTransferCompleteFault `xml:"FaultStruct"`
	StartTime    string                    `xml:"StartTime"`
	CompleteTime string                    `xml:"CompleteTime"`
}

// ParseTransferComplete parses the inner XML of a TransferComplete (or
// AutonomousTransferComplete, whose fields are a superset sharing this
// shape) request element.
func ParseTransferComplete(innerXML []byte) (*TransferComplete, error) {
	wrapped := append([]byte("<TransferComplete>"), innerXML...)
	wrapped = append(wrapped, []byte("</TransferComplete>")...)

	var raw xmlTransferComplete
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse TransferComplete: %w", err)
	}

	tc := &TransferComplete{
		CommandKey:   raw.CommandKey,
		StartTime:    raw.StartTime,
		CompleteTime: raw.CompleteTime,
	}
	if raw.Fault != nil {
		tc.FaultCode = raw.Fault.FaultCode
		tc.FaultString = raw.Fault.FaultString
	}
	return tc, nil
}

// xmlTransferCompleteResponse is the (empty) acknowledgement element.
type xmlTransferCompleteResponse struct {
	XMLName xml.Name `xml:"cwmp:TransferCompleteResponse"`
}

// MarshalTransferCompleteResponse produces the acknowledgement envelope
// for a TransferComplete.
func MarshalTransferCompleteResponse(cwmpID, cwmpNS string) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlTransferCompleteResponse{})
}

type xmlAutonomousTransferCompleteResponse struct {
	XMLName xml.Name `xml:"cwmp:AutonomousTransferCompleteResponse"`
}

// MarshalAutonomousTransferCompleteResponse produces the acknowledgement
// envelope for an AutonomousTransferComplete.
func MarshalAutonomousTransferCompleteResponse(cwmpID, cwmpNS string) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlAutonomousTransferCompleteResponse{})
}

// ACSSupportedMethods is the method list returned to a CPE's
// GetRPCMethods call: the CPE to ACS methods this ACS accepts.
var ACSSupportedMethods = []string{
	"Inform",
	"GetRPCMethods",
	"TransferComplete",
	"AutonomousTransferComplete",
	"DUStateChangeComplete",
	"AutonomousDUStateChangeComplete",
	"RequestDownload",
}

type xmlMethodList struct {
	ArrayType string   `xml:"soap-enc:arrayType,attr"`
	Methods   []string `xml:"string"`
}

type xmlGetRPCMethodsResponse struct {
	XMLName    xml.Name      `xml:"cwmp:GetRPCMethodsResponse"`
	MethodList xmlMethodList `xml:"MethodList"`
}

// MarshalGetRPCMethodsResponse produces the response envelope for a
// CPE-issued GetRPCMethods.
func MarshalGetRPCMethodsResponse(cwmpID, cwmpNS string, methods []string) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlGetRPCMethodsResponse{
		MethodList: xmlMethodList{
			ArrayType: fmt.Sprintf("xsd:string[%d]", len(methods)),
			Methods:   methods,
		},
	})
}
