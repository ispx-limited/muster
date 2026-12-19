package rpc

// Every request type is a Request: it names its RPC and writes its own
// envelope, which is what a CWMP session sends.

// Request is an RPC the ACS sends to a CPE.
type Request interface {
	// Method is the RPC name. The CPE answers with Method + "Response".
	Method() string
	// Marshal writes the whole SOAP envelope.
	Marshal(cwmpID, cwmpNS string) ([]byte, error)
}

// Method implements Request.
func (r *GetParameterValuesRequest) Method() string { return "GetParameterValues" }

// Marshal implements Request.
func (r *GetParameterValuesRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalGetParameterValues(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *SetParameterValuesRequest) Method() string { return "SetParameterValues" }

// Marshal implements Request.
func (r *SetParameterValuesRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalSetParameterValues(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *GetParameterNamesRequest) Method() string { return "GetParameterNames" }

// Marshal implements Request.
func (r *GetParameterNamesRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalGetParameterNames(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *GetParameterAttributesRequest) Method() string { return "GetParameterAttributes" }

// Marshal implements Request.
func (r *GetParameterAttributesRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalGetParameterAttributes(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *SetParameterAttributesRequest) Method() string { return "SetParameterAttributes" }

// Marshal implements Request.
func (r *SetParameterAttributesRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalSetParameterAttributes(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *AddObjectRequest) Method() string { return "AddObject" }

// Marshal implements Request.
func (r *AddObjectRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalAddObject(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *DeleteObjectRequest) Method() string { return "DeleteObject" }

// Marshal implements Request.
func (r *DeleteObjectRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalDeleteObject(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *DownloadRequest) Method() string { return "Download" }

// Marshal implements Request.
func (r *DownloadRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalDownload(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *UploadRequest) Method() string { return "Upload" }

// Marshal implements Request.
func (r *UploadRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalUpload(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *ScheduleDownloadRequest) Method() string { return "ScheduleDownload" }

// Marshal implements Request.
func (r *ScheduleDownloadRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalScheduleDownload(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *CancelTransferRequest) Method() string { return "CancelTransfer" }

// Marshal implements Request.
func (r *CancelTransferRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalCancelTransfer(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *ChangeDUStateRequest) Method() string { return "ChangeDUState" }

// Marshal implements Request.
func (r *ChangeDUStateRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalChangeDUState(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *ScheduleInformRequest) Method() string { return "ScheduleInform" }

// Marshal implements Request.
func (r *ScheduleInformRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalScheduleInform(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *RebootRequest) Method() string { return "Reboot" }

// Marshal implements Request.
func (r *RebootRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalReboot(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *FactoryResetRequest) Method() string { return "FactoryReset" }

// Marshal implements Request.
func (r *FactoryResetRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalFactoryReset(cwmpID, cwmpNS, r)
}

// Method implements Request.
func (r *GetRPCMethodsRequest) Method() string { return "GetRPCMethods" }

// Marshal implements Request.
func (r *GetRPCMethodsRequest) Marshal(cwmpID, cwmpNS string) ([]byte, error) {
	return MarshalGetRPCMethods(cwmpID, cwmpNS, r)
}
