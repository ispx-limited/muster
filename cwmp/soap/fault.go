package soap

import (
	"encoding/xml"
	"fmt"
)

// ACS fault codes from TR-069 Annex A, 8000 to 8005, sent by the ACS.
// The 9xxx range belongs to the CPE; a conformant CPE can mishandle an
// ACS fault sent with a 9xxx code.
const (
	FaultMethodNotSupported = 8000
	FaultRequestDenied      = 8001
	FaultInternalError      = 8002
	FaultInvalidArguments   = 8003
	FaultResourcesExceeded  = 8004
	// FaultRetryRequest tells the CPE to retry the session later with
	// its normal retry backoff. It is the way TR-069 allows an ACS to
	// turn a session away for load.
	FaultRetryRequest = 8005
)

// CPE fault codes from TR-069 Annex A (9001 to 9013, returned by the CPE).
const (
	CPEFaultRequestDenied           = 9001
	CPEFaultInternalError           = 9002
	CPEFaultInvalidArguments        = 9003
	CPEFaultResourcesExceeded       = 9004
	CPEFaultInvalidParameterName    = 9005
	CPEFaultInvalidParameterType    = 9006
	CPEFaultInvalidParameterValue   = 9007
	CPEFaultNonWritableParameter    = 9008
	CPEFaultNotificationRejected    = 9009
	CPEFaultDownloadFailure         = 9010
	CPEFaultUploadFailure           = 9011
	CPEFaultFileTransferAuthFailure = 9012
	CPEFaultUnsupportedProtocol     = 9013
	CPEFaultFileCorrupted           = 9018
	CPEFaultFileAuthFailure         = 9019
)

// IsPermanentCPEFault reports whether a CPE fault code names a
// deterministic rejection of the request itself: the same RPC sent to
// the same CPE will be rejected the same way every time, so a retry only
// burns the task's budget and delays the failure. These are the
// parameter- and argument-shaped faults (9003, 9005, 9006, 9007, 9008).
//
// The transient CPE faults are deliberately excluded: request denied
// (9001), internal error (9002) and resources exceeded (9004) describe
// the CPE's state at that moment, not the request, and a later attempt
// can succeed.
func IsPermanentCPEFault(code int) bool {
	switch code {
	case CPEFaultInvalidArguments,
		CPEFaultInvalidParameterName,
		CPEFaultInvalidParameterType,
		CPEFaultInvalidParameterValue,
		CPEFaultNonWritableParameter:
		return true
	default:
		return false
	}
}

// IsPermanentTransferFault reports whether a TransferComplete fault says
// the file itself is unusable to this CPE: corrupt (9018), failing the
// CPE's authentication of it (9019), or offered over a protocol it does
// not speak (9013). The task carries the same URL on every attempt, so a
// retry downloads the same rejected file. A generic download failure
// (9010) and the reachability faults stay retryable: a network that
// failed once can work the next time.
func IsPermanentTransferFault(code int) bool {
	switch code {
	case CPEFaultUnsupportedProtocol, CPEFaultFileCorrupted, CPEFaultFileAuthFailure:
		return true
	default:
		return false
	}
}

// FaultString returns a human-readable description for a CWMP fault code.
func FaultString(code int) string {
	switch code {
	case FaultMethodNotSupported:
		return "Method not supported"
	case FaultRequestDenied:
		return "Request denied"
	case FaultInternalError:
		return "Internal error"
	case FaultInvalidArguments:
		return "Invalid arguments"
	case FaultResourcesExceeded:
		return "Resources exceeded"
	case FaultRetryRequest:
		return "Retry request"
	default:
		return "Unknown fault"
	}
}

// MarshalFault produces a complete SOAP envelope containing a SOAP Fault
// with a CWMP Fault detail element. The cwmpNamespace should match the
// CPE's request namespace. If empty, defaults to cwmp-1-2.
func MarshalFault(cwmpID string, cwmpNamespace string, faultCode int, faultString string) ([]byte, error) {
	// Same fallback as MarshalEnvelope: never emit an envelope whose
	// cwmp namespace no CPE recognizes.
	if !IsCWMPNamespace(cwmpNamespace) {
		cwmpNamespace = "urn:dslforum-org:cwmp-1-2"
	}
	if faultString == "" {
		faultString = FaultString(faultCode)
	}

	// Determine the SOAP faultcode: Client when the CPE's request was
	// the problem (unsupported method, bad arguments, denied), Server
	// when the ACS-side condition caused it (internal error, resource
	// pressure, retry-later).
	soapFaultCode := "Server"
	switch faultCode {
	case FaultMethodNotSupported, FaultRequestDenied, FaultInvalidArguments:
		soapFaultCode = "Client"
	}

	type xmlCWMPFault struct {
		XMLName     xml.Name `xml:"cwmp:Fault"`
		FaultCode   int      `xml:"FaultCode"`
		FaultString string   `xml:"FaultString"`
	}
	type xmlDetail struct {
		XMLName xml.Name `xml:"detail"`
		Fault   xmlCWMPFault
	}
	type xmlSOAPFault struct {
		XMLName     xml.Name `xml:"soap:Fault"`
		FaultCode   string   `xml:"faultcode"`
		FaultString string   `xml:"faultstring"`
		Detail      xmlDetail
	}
	type xmlID struct {
		XMLName        xml.Name `xml:"cwmp:ID"`
		MustUnderstand string   `xml:"soap:mustUnderstand,attr"`
		Value          string   `xml:",chardata"`
	}
	type xmlHeader struct {
		XMLName xml.Name `xml:"soap:Header"`
		ID      *xmlID   `xml:",omitempty"`
	}
	type xmlBody struct {
		XMLName xml.Name `xml:"soap:Body"`
		Fault   xmlSOAPFault
	}
	type xmlEnvelope struct {
		XMLName xml.Name `xml:"soap:Envelope"`
		NSsoap  string   `xml:"xmlns:soap,attr"`
		NScwmp  string   `xml:"xmlns:cwmp,attr"`
		Header  *xmlHeader
		Body    xmlBody
	}

	env := xmlEnvelope{
		NSsoap: NSSOAPEnvelope,
		NScwmp: cwmpNamespace,
		Body: xmlBody{
			Fault: xmlSOAPFault{
				FaultCode:   soapFaultCode,
				FaultString: "CWMP fault",
				Detail: xmlDetail{
					Fault: xmlCWMPFault{
						FaultCode:   faultCode,
						FaultString: faultString,
					},
				},
			},
		},
	}

	// Include header with ID only if we have one.
	if cwmpID != "" {
		env.Header = &xmlHeader{
			ID: &xmlID{
				MustUnderstand: "1",
				Value:          cwmpID,
			},
		}
	}

	output, err := xml.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("soap: marshal fault: %w", err)
	}

	return append([]byte(xml.Header), output...), nil
}

// CPEFault represents a parsed CWMP Fault from a CPE response.
type CPEFault struct {
	FaultCode                int                       `json:"fault_code"`
	FaultString              string                    `json:"fault_string"`
	SetParameterValuesFaults []SetParameterValuesFault `json:"set_parameter_values_faults,omitempty"`
}

// SetParameterValuesFault represents a per-parameter fault detail.
type SetParameterValuesFault struct {
	ParameterName string `json:"parameter_name"`
	FaultCode     int    `json:"fault_code"`
	FaultString   string `json:"fault_string"`
}

// xmlCWMPFaultInner is the XML deserialization target for the cwmp:Fault element
// inside <detail>.
type xmlCWMPFaultInner struct {
	FaultCode   int                      `xml:"FaultCode"`
	FaultString string                   `xml:"FaultString"`
	SPVFaults   []xmlSetParamValuesFault `xml:"SetParameterValuesFault"`
}

// xmlSOAPFaultParse is the XML deserialization target for the full <soap:Fault>
// inner XML. The CWMP fault data lives inside <detail><cwmp:Fault>.
type xmlSOAPFaultParse struct {
	// SOAP-level fields (lowercase per SOAP 1.1 spec).
	FaultCode   string `xml:"faultcode"`
	FaultString string `xml:"faultstring"`
	Detail      struct {
		Fault xmlCWMPFaultInner `xml:"Fault"`
	} `xml:"detail"`
}

type xmlSetParamValuesFault struct {
	ParameterName string `xml:"ParameterName"`
	FaultCode     int    `xml:"FaultCode"`
	FaultString   string `xml:"FaultString"`
}

// ParseFault parses the inner XML of a <soap:Fault> element from a CPE response.
// The innerXML should be the content inside <soap:Fault> (as returned by the SOAP
// envelope parser's Body.InnerXML when the method is "Fault").
//
// The SOAP Fault structure is:
//
//	<soap:Fault>
//	  <faultcode>Client</faultcode>
//	  <faultstring>CWMP fault</faultstring>
//	  <detail>
//	    <cwmp:Fault>
//	      <FaultCode>9005</FaultCode>
//	      <FaultString>Invalid parameter name</FaultString>
//	    </cwmp:Fault>
//	  </detail>
//	</soap:Fault>
func ParseFault(innerXML []byte) (*CPEFault, error) {
	// Wrap in root element for unmarshaling (same pattern as inform parser).
	wrapped := append([]byte("<Fault>"), innerXML...)
	wrapped = append(wrapped, []byte("</Fault>")...)

	var sf xmlSOAPFaultParse
	if err := xml.Unmarshal(wrapped, &sf); err != nil {
		return nil, fmt.Errorf("soap: parse cpe fault: %w", err)
	}

	f := sf.Detail.Fault
	result := &CPEFault{
		FaultCode:   f.FaultCode,
		FaultString: f.FaultString,
	}
	for _, spvf := range f.SPVFaults {
		result.SetParameterValuesFaults = append(result.SetParameterValuesFaults, SetParameterValuesFault(spvf))
	}
	return result, nil
}
