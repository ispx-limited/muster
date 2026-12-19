package rpc

import (
	"encoding/xml"
	"fmt"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// GetRPCMethodsRequest is the ACS to CPE GetRPCMethods payload (TR-069
// A.3.1.1). It has no arguments.
type GetRPCMethodsRequest struct{}

// GetRPCMethodsResponse lists the RPCs the CPE supports.
type GetRPCMethodsResponse struct {
	Methods []string `json:"methods"`
}

type xmlGetRPCMethods struct {
	XMLName xml.Name `xml:"cwmp:GetRPCMethods"`
}

// MarshalGetRPCMethods produces a SOAP envelope for a GetRPCMethods RPC.
func MarshalGetRPCMethods(cwmpID, cwmpNS string, _ *GetRPCMethodsRequest) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlGetRPCMethods{})
}

// ParseGetRPCMethodsResponse parses the inner XML of a
// GetRPCMethodsResponse.
func ParseGetRPCMethodsResponse(innerXML []byte) (*GetRPCMethodsResponse, error) {
	wrapped := append([]byte("<GetRPCMethodsResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</GetRPCMethodsResponse>")...)

	var raw struct {
		MethodList struct {
			Methods []string `xml:"string"`
		} `xml:"MethodList"`
	}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse GetRPCMethods response: %w", err)
	}
	methods := raw.MethodList.Methods
	if methods == nil {
		methods = []string{}
	}
	return &GetRPCMethodsResponse{Methods: methods}, nil
}
