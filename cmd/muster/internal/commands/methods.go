package commands

import (
	"encoding/json"
	"fmt"

	"github.com/ispx-limited/muster/cwmp/rpc"
)

// method is one RPC the API can send: how to read its arguments and how
// to read the CPE's answer.
type method struct {
	request func() rpc.Request
	parse   func([]byte) (any, error)
}

func parser[R any](f func([]byte) (*R, error)) func([]byte) (any, error) {
	return func(b []byte) (any, error) { return f(b) }
}

var methods = map[string]method{
	"GetParameterValues":     {func() rpc.Request { return &rpc.GetParameterValuesRequest{} }, parser(rpc.ParseGetParameterValuesResponse)},
	"SetParameterValues":     {func() rpc.Request { return &rpc.SetParameterValuesRequest{} }, parser(rpc.ParseSetParameterValuesResponse)},
	"GetParameterNames":      {func() rpc.Request { return &rpc.GetParameterNamesRequest{} }, parser(rpc.ParseGetParameterNamesResponse)},
	"GetParameterAttributes": {func() rpc.Request { return &rpc.GetParameterAttributesRequest{} }, parser(rpc.ParseGetParameterAttributesResponse)},
	"SetParameterAttributes": {func() rpc.Request { return &rpc.SetParameterAttributesRequest{} }, parser(rpc.ParseSetParameterAttributesResponse)},
	"AddObject":              {func() rpc.Request { return &rpc.AddObjectRequest{} }, parser(rpc.ParseAddObjectResponse)},
	"DeleteObject":           {func() rpc.Request { return &rpc.DeleteObjectRequest{} }, parser(rpc.ParseDeleteObjectResponse)},
	"Download":               {func() rpc.Request { return &rpc.DownloadRequest{} }, parser(rpc.ParseDownloadResponse)},
	"Upload":                 {func() rpc.Request { return &rpc.UploadRequest{} }, parser(rpc.ParseUploadResponse)},
	"ScheduleDownload":       {func() rpc.Request { return &rpc.ScheduleDownloadRequest{} }, parser(rpc.ParseScheduleDownloadResponse)},
	"CancelTransfer":         {func() rpc.Request { return &rpc.CancelTransferRequest{} }, parser(rpc.ParseCancelTransferResponse)},
	"ChangeDUState":          {func() rpc.Request { return &rpc.ChangeDUStateRequest{} }, parser(rpc.ParseChangeDUStateResponse)},
	"ScheduleInform":         {func() rpc.Request { return &rpc.ScheduleInformRequest{} }, parser(rpc.ParseScheduleInformResponse)},
	"Reboot":                 {func() rpc.Request { return &rpc.RebootRequest{} }, parser(rpc.ParseRebootResponse)},
	"FactoryReset":           {func() rpc.Request { return &rpc.FactoryResetRequest{} }, parser(rpc.ParseFactoryResetResponse)},
	"GetRPCMethods":          {func() rpc.Request { return &rpc.GetRPCMethodsRequest{} }, parser(rpc.ParseGetRPCMethodsResponse)},
}

// RPC is one RPC as the API names it: the TR-069 method and its
// arguments in snake case.
type RPC struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// decode reads an RPC's arguments into its request type. Unknown
// arguments are refused, so a misspelt one is not silently dropped.
func decode(r RPC) (rpc.Request, error) {
	m, ok := methods[r.Method]
	if !ok {
		return nil, fmt.Errorf("unknown method %q", r.Method)
	}
	req := m.request()
	if len(r.Params) > 0 && string(r.Params) != "null" {
		dec := json.NewDecoder(bytesReader(r.Params))
		dec.DisallowUnknownFields()
		if err := dec.Decode(req); err != nil {
			return nil, fmt.Errorf("%s params: %v", r.Method, err)
		}
	}
	if spv, ok := req.(*rpc.SetParameterValuesRequest); ok {
		if len(spv.Parameters) == 0 {
			return nil, fmt.Errorf("SetParameterValues needs at least one parameter")
		}
		for _, p := range spv.Parameters {
			// muster knows no data model, so it cannot supply a type.
			if p.Type == "" {
				return nil, fmt.Errorf("SetParameterValues: %s needs a type, such as xsd:string", p.Name)
			}
		}
	}
	// Writing the envelope checks what the RPC itself requires, such as
	// an object path ending in a dot.
	if _, err := req.Marshal("0", "urn:dslforum-org:cwmp-1-0"); err != nil {
		return nil, err
	}
	return req, nil
}
