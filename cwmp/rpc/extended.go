package rpc

import (
	"encoding/xml"
	"fmt"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// The extended RPC set: scheduling, transfer management and TR-157
// software modules. ScheduleDownload and ChangeDUState never complete
// in session. Like a Download answered with Status 1, the outcome
// arrives later in a TransferComplete or a DUStateChangeComplete that
// carries the CommandKey the request was sent with.

// ScheduleInformRequest is the ACS to CPE ScheduleInform payload
// (TR-069 A.3.2.5): ask the CPE to open a session after a delay.
type ScheduleInformRequest struct {
	// DelaySeconds must be positive; the CPE informs with event
	// "M ScheduleInform" once it elapses.
	DelaySeconds uint32 `json:"delay_seconds"`
	CommandKey   string `json:"command_key,omitempty"`
}

// ScheduleInformResponse is the (empty) CPE to ACS response payload.
type ScheduleInformResponse struct{}

type xmlScheduleInform struct {
	XMLName      xml.Name `xml:"cwmp:ScheduleInform"`
	DelaySeconds uint32   `xml:"DelaySeconds"`
	CommandKey   string   `xml:"CommandKey"`
}

// MarshalScheduleInform produces a SOAP envelope for a ScheduleInform RPC.
func MarshalScheduleInform(cwmpID, cwmpNS string, req *ScheduleInformRequest) ([]byte, error) {
	if req.DelaySeconds == 0 {
		return nil, fmt.Errorf("ScheduleInform: delay_seconds must be positive")
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlScheduleInform{
		DelaySeconds: req.DelaySeconds,
		CommandKey:   req.CommandKey,
	})
}

// ParseScheduleInformResponse parses the (empty) response.
func ParseScheduleInformResponse(innerXML []byte) (*ScheduleInformResponse, error) {
	wrapped := append([]byte("<ScheduleInformResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</ScheduleInformResponse>")...)
	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse ScheduleInform response: %w", err)
	}
	return &ScheduleInformResponse{}, nil
}

// TimeWindow is one entry in a ScheduleDownload's window list
// (TR-069 A.4.1.8). Start and End are seconds from the request.
type TimeWindow struct {
	WindowStart uint32 `json:"window_start"`
	WindowEnd   uint32 `json:"window_end"`
	// WindowMode is one of the spec's URN modes ("1 At Any Time
	// Within Time Window", ...). Passed through verbatim; the CPE
	// validates.
	WindowMode  string `json:"window_mode"`
	UserMessage string `json:"user_message,omitempty"`
	MaxRetries  int    `json:"max_retries"`
}

// ScheduleDownloadRequest is the ACS to CPE ScheduleDownload payload:
// a Download bound to one or two time windows. The response is empty;
// the outcome always arrives via TransferComplete.
type ScheduleDownloadRequest struct {
	CommandKey     string       `json:"command_key"`
	FileType       string       `json:"file_type"`
	URL            string       `json:"url"`
	Username       string       `json:"username,omitempty"`
	Password       string       `json:"password,omitempty"`
	FileSize       int          `json:"file_size"`
	TargetFileName string       `json:"target_filename,omitempty"`
	TimeWindows    []TimeWindow `json:"time_windows"`
}

// ScheduleDownloadResponse is the (empty) CPE to ACS response payload.
type ScheduleDownloadResponse struct{}

type xmlTimeWindowStruct struct {
	WindowStart uint32 `xml:"WindowStart"`
	WindowEnd   uint32 `xml:"WindowEnd"`
	WindowMode  string `xml:"WindowMode"`
	UserMessage string `xml:"UserMessage"`
	MaxRetries  int    `xml:"MaxRetries"`
}

type xmlTimeWindowList struct {
	ArrayType string                `xml:"soap-enc:arrayType,attr"`
	Windows   []xmlTimeWindowStruct `xml:"TimeWindowStruct"`
}

type xmlScheduleDownload struct {
	XMLName        xml.Name          `xml:"cwmp:ScheduleDownload"`
	CommandKey     string            `xml:"CommandKey"`
	FileType       string            `xml:"FileType"`
	URL            string            `xml:"URL"`
	Username       string            `xml:"Username"`
	Password       string            `xml:"Password"`
	FileSize       int               `xml:"FileSize"`
	TargetFileName string            `xml:"TargetFileName"`
	TimeWindowList xmlTimeWindowList `xml:"TimeWindowList"`
}

// MarshalScheduleDownload produces a SOAP envelope for a ScheduleDownload RPC.
func MarshalScheduleDownload(cwmpID, cwmpNS string, req *ScheduleDownloadRequest) ([]byte, error) {
	if req.URL == "" || req.FileType == "" {
		return nil, fmt.Errorf("ScheduleDownload: url and file_type are required")
	}
	// TR-069 Table 42: one or two windows.
	if n := len(req.TimeWindows); n < 1 || n > 2 {
		return nil, fmt.Errorf("ScheduleDownload: time_windows must have 1 or 2 entries, got %d", n)
	}
	windows := make([]xmlTimeWindowStruct, len(req.TimeWindows))
	for i, w := range req.TimeWindows {
		if w.WindowEnd < w.WindowStart {
			return nil, fmt.Errorf("ScheduleDownload: window %d ends before it starts", i)
		}
		windows[i] = xmlTimeWindowStruct(w)
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlScheduleDownload{
		CommandKey:     req.CommandKey,
		FileType:       req.FileType,
		URL:            req.URL,
		Username:       req.Username,
		Password:       req.Password,
		FileSize:       req.FileSize,
		TargetFileName: req.TargetFileName,
		TimeWindowList: xmlTimeWindowList{
			ArrayType: fmt.Sprintf("cwmp:TimeWindowStruct[%d]", len(windows)),
			Windows:   windows,
		},
	})
}

// ParseScheduleDownloadResponse parses the (empty) response.
func ParseScheduleDownloadResponse(innerXML []byte) (*ScheduleDownloadResponse, error) {
	wrapped := append([]byte("<ScheduleDownloadResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</ScheduleDownloadResponse>")...)
	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse ScheduleDownload response: %w", err)
	}
	return &ScheduleDownloadResponse{}, nil
}

// CancelTransferRequest is the ACS to CPE CancelTransfer payload
// (TR-069 A.4.1.7): cancel a queued transfer by its CommandKey.
//
// A cancelled transfer is never reported in a TransferComplete.
type CancelTransferRequest struct {
	CommandKey string `json:"command_key"`
}

// CancelTransferResponse is the (empty) CPE to ACS response payload.
type CancelTransferResponse struct{}

type xmlCancelTransfer struct {
	XMLName    xml.Name `xml:"cwmp:CancelTransfer"`
	CommandKey string   `xml:"CommandKey"`
}

// MarshalCancelTransfer produces a SOAP envelope for a CancelTransfer RPC.
func MarshalCancelTransfer(cwmpID, cwmpNS string, req *CancelTransferRequest) ([]byte, error) {
	if req.CommandKey == "" {
		return nil, fmt.Errorf("CancelTransfer: command_key is required")
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlCancelTransfer{CommandKey: req.CommandKey})
}

// ParseCancelTransferResponse parses the (empty) response.
func ParseCancelTransferResponse(innerXML []byte) (*CancelTransferResponse, error) {
	wrapped := append([]byte("<CancelTransferResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</CancelTransferResponse>")...)
	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse CancelTransfer response: %w", err)
	}
	return &CancelTransferResponse{}, nil
}

// DUStateOperation is one operation in a ChangeDUState request
// (TR-069 A.4.1.10, TR-157 software modules). Operation selects the
// struct: "install" (url, optional uuid/username/password/
// execution_env_ref), "update" (uuid and/or version select the DU,
// url the image) or "uninstall" (uuid, optional version and
// execution_env_ref).
type DUStateOperation struct {
	Operation       string `json:"operation"`
	URL             string `json:"url,omitempty"`
	UUID            string `json:"uuid,omitempty"`
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	ExecutionEnvRef string `json:"execution_env_ref,omitempty"`
	Version         string `json:"version,omitempty"`
}

// ChangeDUStateRequest is the ACS to CPE ChangeDUState payload. The
// response is empty; the outcome arrives via DUStateChangeComplete.
type ChangeDUStateRequest struct {
	Operations []DUStateOperation `json:"operations"`
	CommandKey string             `json:"command_key,omitempty"`
}

// ChangeDUStateResponse is the (empty) CPE to ACS response payload.
type ChangeDUStateResponse struct{}

// Each operation is its own Operations element whose xsi:type names
// the struct (cwmp-1-2.xsd: Operations is the abstract OperationStruct,
// maxOccurs unbounded). CPEs dispatch on that attribute; a SOAP array
// of bare InstallOpStruct elements is rejected as missing Operations.
type xmlInstallOp struct {
	XMLName         xml.Name `xml:"Operations"`
	Type            string   `xml:"xsi:type,attr"`
	URL             string   `xml:"URL"`
	UUID            string   `xml:"UUID"`
	Username        string   `xml:"Username"`
	Password        string   `xml:"Password"`
	ExecutionEnvRef string   `xml:"ExecutionEnvRef"`
}

type xmlUpdateOp struct {
	XMLName  xml.Name `xml:"Operations"`
	Type     string   `xml:"xsi:type,attr"`
	UUID     string   `xml:"UUID"`
	Version  string   `xml:"Version"`
	URL      string   `xml:"URL"`
	Username string   `xml:"Username"`
	Password string   `xml:"Password"`
}

type xmlUninstallOp struct {
	XMLName         xml.Name `xml:"Operations"`
	Type            string   `xml:"xsi:type,attr"`
	UUID            string   `xml:"UUID"`
	Version         string   `xml:"Version"`
	ExecutionEnvRef string   `xml:"ExecutionEnvRef"`
}

type xmlChangeDUState struct {
	XMLName    xml.Name `xml:"cwmp:ChangeDUState"`
	Operations []any    `xml:",any"`
	CommandKey string   `xml:"CommandKey"`
}

// MarshalChangeDUState produces a SOAP envelope for a ChangeDUState RPC.
func MarshalChangeDUState(cwmpID, cwmpNS string, req *ChangeDUStateRequest) ([]byte, error) {
	if len(req.Operations) == 0 {
		return nil, fmt.Errorf("ChangeDUState: operations is empty")
	}
	ops := make([]any, 0, len(req.Operations))
	for i, op := range req.Operations {
		switch op.Operation {
		case "install":
			if op.URL == "" {
				return nil, fmt.Errorf("ChangeDUState: install operation %d needs a url", i)
			}
			ops = append(ops, xmlInstallOp{
				Type: "cwmp:InstallOpStruct",
				URL:  op.URL, UUID: op.UUID,
				Username: op.Username, Password: op.Password,
				ExecutionEnvRef: op.ExecutionEnvRef,
			})
		case "update":
			ops = append(ops, xmlUpdateOp{
				Type: "cwmp:UpdateOpStruct",
				UUID: op.UUID, Version: op.Version, URL: op.URL,
				Username: op.Username, Password: op.Password,
			})
		case "uninstall":
			if op.UUID == "" {
				return nil, fmt.Errorf("ChangeDUState: uninstall operation %d needs a uuid", i)
			}
			ops = append(ops, xmlUninstallOp{
				Type: "cwmp:UninstallOpStruct",
				UUID: op.UUID, Version: op.Version,
				ExecutionEnvRef: op.ExecutionEnvRef,
			})
		default:
			return nil, fmt.Errorf("ChangeDUState: operation %d has unknown type %q (install|update|uninstall)", i, op.Operation)
		}
	}
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlChangeDUState{
		Operations: ops,
		CommandKey: req.CommandKey,
	})
}

// ParseChangeDUStateResponse parses the (empty) response.
func ParseChangeDUStateResponse(innerXML []byte) (*ChangeDUStateResponse, error) {
	wrapped := append([]byte("<ChangeDUStateResponse>"), innerXML...)
	wrapped = append(wrapped, []byte("</ChangeDUStateResponse>")...)
	var raw struct{}
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse ChangeDUState response: %w", err)
	}
	return &ChangeDUStateResponse{}, nil
}

// DUOpResult is one deployment unit's outcome in a
// DUStateChangeComplete report.
type DUOpResult struct {
	UUID                 string `json:"uuid"`
	DeploymentUnitRef    string `json:"deployment_unit_ref,omitempty"`
	Version              string `json:"version,omitempty"`
	CurrentState         string `json:"current_state,omitempty"`
	Resolved             bool   `json:"resolved"`
	ExecutionUnitRefList string `json:"execution_unit_ref_list,omitempty"`
	StartTime            string `json:"start_time,omitempty"`
	CompleteTime         string `json:"complete_time,omitempty"`
	FaultCode            int    `json:"fault_code,omitempty"`
	FaultString          string `json:"fault_string,omitempty"`
}

// DUStateChangeComplete is the CPE to ACS report that a ChangeDUState
// finished (TR-069 A.4.2.3). Retried by the CPE until acknowledged,
// like TransferComplete.
type DUStateChangeComplete struct {
	CommandKey string       `json:"command_key"`
	Results    []DUOpResult `json:"results"`
}

// AnyFault reports whether any operation in the batch faulted.
func (d *DUStateChangeComplete) AnyFault() (int, string) {
	for _, r := range d.Results {
		if r.FaultCode != 0 {
			return r.FaultCode, r.FaultString
		}
	}
	return 0, ""
}

type xmlDUOpResult struct {
	UUID                 string                    `xml:"UUID"`
	DeploymentUnitRef    string                    `xml:"DeploymentUnitRef"`
	Version              string                    `xml:"Version"`
	CurrentState         string                    `xml:"CurrentState"`
	Resolved             xsdBool                   `xml:"Resolved"`
	ExecutionUnitRefList string                    `xml:"ExecutionUnitRefList"`
	StartTime            string                    `xml:"StartTime"`
	CompleteTime         string                    `xml:"CompleteTime"`
	Fault                *xmlTransferCompleteFault `xml:"Fault>FaultStruct"`
}

type xmlDUStateChangeComplete struct {
	Results    []xmlDUOpResult `xml:"Results>OpResultStruct"`
	CommandKey string          `xml:"CommandKey"`
}

// ParseDUStateChangeComplete parses the inner XML of a
// DUStateChangeComplete (or the Autonomous variant, whose result
// shape is shared) request element.
func ParseDUStateChangeComplete(innerXML []byte) (*DUStateChangeComplete, error) {
	wrapped := append([]byte("<DUStateChangeComplete>"), innerXML...)
	wrapped = append(wrapped, []byte("</DUStateChangeComplete>")...)

	var raw xmlDUStateChangeComplete
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse DUStateChangeComplete: %w", err)
	}
	out := &DUStateChangeComplete{CommandKey: raw.CommandKey}
	for _, r := range raw.Results {
		res := DUOpResult{
			UUID:                 r.UUID,
			DeploymentUnitRef:    r.DeploymentUnitRef,
			Version:              r.Version,
			CurrentState:         r.CurrentState,
			Resolved:             bool(r.Resolved),
			ExecutionUnitRefList: r.ExecutionUnitRefList,
			StartTime:            r.StartTime,
			CompleteTime:         r.CompleteTime,
		}
		if r.Fault != nil {
			res.FaultCode = r.Fault.FaultCode
			res.FaultString = r.Fault.FaultString
		}
		out.Results = append(out.Results, res)
	}
	return out, nil
}

type xmlDUStateChangeCompleteResponse struct {
	XMLName xml.Name `xml:"cwmp:DUStateChangeCompleteResponse"`
}

// MarshalDUStateChangeCompleteResponse produces the acknowledgement
// envelope for a DUStateChangeComplete.
func MarshalDUStateChangeCompleteResponse(cwmpID, cwmpNS string) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlDUStateChangeCompleteResponse{})
}

type xmlAutonomousDUStateChangeCompleteResponse struct {
	XMLName xml.Name `xml:"cwmp:AutonomousDUStateChangeCompleteResponse"`
}

// MarshalAutonomousDUStateChangeCompleteResponse produces the
// acknowledgement envelope for an AutonomousDUStateChangeComplete.
func MarshalAutonomousDUStateChangeCompleteResponse(cwmpID, cwmpNS string) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlAutonomousDUStateChangeCompleteResponse{})
}

// RequestDownload is the CPE to ACS ask for the ACS to initiate a
// Download (TR-069 A.4.2.2). Acknowledged and logged; whether to act
// on it is operator policy (choosing an image URL is config, not
// protocol), and the spec permits the ACS to take no action.
type RequestDownload struct {
	FileType     string            `json:"file_type"`
	FileTypeArgs map[string]string `json:"file_type_args,omitempty"`
}

type xmlArgStruct struct {
	Name  string `xml:"Name"`
	Value string `xml:"Value"`
}

type xmlRequestDownload struct {
	FileType     string         `xml:"FileType"`
	FileTypeArgs []xmlArgStruct `xml:"FileTypeArg>ArgStruct"`
}

// ParseRequestDownload parses the inner XML of a RequestDownload
// request element.
func ParseRequestDownload(innerXML []byte) (*RequestDownload, error) {
	wrapped := append([]byte("<RequestDownload>"), innerXML...)
	wrapped = append(wrapped, []byte("</RequestDownload>")...)

	var raw xmlRequestDownload
	if err := xml.Unmarshal(wrapped, &raw); err != nil {
		return nil, fmt.Errorf("rpc: parse RequestDownload: %w", err)
	}
	out := &RequestDownload{FileType: raw.FileType}
	if len(raw.FileTypeArgs) > 0 {
		out.FileTypeArgs = make(map[string]string, len(raw.FileTypeArgs))
		for _, a := range raw.FileTypeArgs {
			out.FileTypeArgs[a.Name] = a.Value
		}
	}
	return out, nil
}

type xmlRequestDownloadResponse struct {
	XMLName xml.Name `xml:"cwmp:RequestDownloadResponse"`
}

// MarshalRequestDownloadResponse produces the acknowledgement envelope
// for a RequestDownload.
func MarshalRequestDownloadResponse(cwmpID, cwmpNS string) ([]byte, error) {
	return soap.MarshalEnvelope(cwmpID, cwmpNS, xmlRequestDownloadResponse{})
}
