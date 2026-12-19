package rpc

import (
	"encoding/xml"
	"strings"
)

// xsdBool handles TR-069 boolean XML values: "0", "1", "true", "false" (case-insensitive).
// Go's xml.Unmarshal only handles "true"/"false", so we need custom marshaling.
type xsdBool bool

func (b xsdBool) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	val := "0"
	if b {
		val = "1"
	}
	return e.EncodeElement(val, start)
}

func (b *xsdBool) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var s string
	if err := d.DecodeElement(&s, &start); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true":
		*b = true
	default:
		*b = false
	}
	return nil
}

// ParameterValue represents a single TR-069 parameter name-value-type triple.
type ParameterValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

// GetParameterValuesRequest is the ACS to CPE GetParameterValues payload.
type GetParameterValuesRequest struct {
	ParameterNames []string `json:"parameter_names"`
}

// GetParameterValuesResponse is the CPE to ACS GetParameterValuesResponse payload.
type GetParameterValuesResponse struct {
	Parameters []ParameterValue `json:"parameters"`
}

// SetParameterValuesRequest is the ACS to CPE SetParameterValues payload.
type SetParameterValuesRequest struct {
	Parameters   []ParameterValue `json:"parameters"`
	ParameterKey string           `json:"parameter_key"`
}

// SetParameterValuesResponse is the CPE to ACS SetParameterValuesResponse payload.
type SetParameterValuesResponse struct {
	Status int `json:"status"`
}

// RebootRequest is the ACS to CPE Reboot payload.
type RebootRequest struct {
	CommandKey string `json:"command_key"`
}

// RebootResponse is the CPE to ACS RebootResponse payload (empty).
type RebootResponse struct{}

// GetParameterNamesRequest is the ACS to CPE GetParameterNames payload.
type GetParameterNamesRequest struct {
	ParameterPath string `json:"parameter_path"` // e.g., "Device.WiFi.SSID."
	NextLevel     bool   `json:"next_level"`     // true=immediate children, false=full subtree
}

// ParameterInfoStruct is a single entry in a GetParameterNamesResponse.
type ParameterInfoStruct struct {
	Name     string `json:"name"`     // full parameter path
	Writable bool   `json:"writable"` // true if writable (default false for non-compliant CPEs)
}

// GetParameterNamesResponse is the CPE to ACS GetParameterNamesResponse payload.
type GetParameterNamesResponse struct {
	ParameterList []ParameterInfoStruct `json:"parameter_list"`
}

// DownloadRequest is the ACS to CPE Download payload (TR-069 §A.3.2.8).
type DownloadRequest struct {
	CommandKey     string `json:"command_key"`
	FileType       string `json:"file_type"` // "1 Firmware Upgrade Image", "3 Vendor Configuration File", etc.
	URL            string `json:"url"`
	Username       string `json:"username,omitempty"`
	Password       string `json:"password,omitempty"`
	FileSize       int    `json:"file_size"`
	TargetFileName string `json:"target_filename,omitempty"`
	DelaySeconds   int    `json:"delay_seconds"`
	SuccessURL     string `json:"success_url,omitempty"`
	FailureURL     string `json:"failure_url,omitempty"`
}

// DownloadResponse is the CPE to ACS DownloadResponse payload.
// Status: 0=completed synchronously, 1=accepted (async, pending TransferComplete).
type DownloadResponse struct {
	Status       int    `json:"status"`
	StartTime    string `json:"start_time"`
	CompleteTime string `json:"complete_time"`
}

// UploadRequest is the ACS to CPE Upload payload (TR-069 §A.3.2.9).
type UploadRequest struct {
	CommandKey   string `json:"command_key"`
	FileType     string `json:"file_type"` // "1 Vendor Configuration File", "2 Vendor Log File", etc.
	URL          string `json:"url"`
	Username     string `json:"username,omitempty"`
	Password     string `json:"password,omitempty"`
	DelaySeconds int    `json:"delay_seconds"`
}

// UploadResponse is the CPE to ACS UploadResponse payload.
type UploadResponse struct {
	Status       int    `json:"status"`
	StartTime    string `json:"start_time"`
	CompleteTime string `json:"complete_time"`
}

// FactoryResetRequest is the ACS to CPE FactoryReset payload (empty).
type FactoryResetRequest struct{}

// FactoryResetResponse is the CPE to ACS FactoryResetResponse payload (empty).
type FactoryResetResponse struct{}

// AddObjectRequest is the ACS to CPE AddObject payload (TR-069 A.3.2.6).
type AddObjectRequest struct {
	// ObjectName is the multi-instance object the new instance is
	// created under, ending in ".", such as "Device.WiFi.SSID.".
	ObjectName   string `json:"object_name"`
	ParameterKey string `json:"parameter_key,omitempty"`
}

// AddObjectResponse is the CPE to ACS AddObjectResponse payload.
// Status 0 means applied, 1 means applied once the CPE reboots.
type AddObjectResponse struct {
	InstanceNumber int `json:"instance_number"`
	Status         int `json:"status"`
}

// DeleteObjectRequest is the ACS to CPE DeleteObject payload (TR-069
// A.3.2.7).
type DeleteObjectRequest struct {
	// ObjectName is the instance to delete, ending in its instance
	// number and ".", such as "Device.WiFi.SSID.3.".
	ObjectName   string `json:"object_name"`
	ParameterKey string `json:"parameter_key,omitempty"`
}

// DeleteObjectResponse is the CPE to ACS DeleteObjectResponse payload.
type DeleteObjectResponse struct {
	Status int `json:"status"`
}

// GetParameterAttributesRequest is the ACS to CPE GetParameterAttributes
// payload (TR-069 A.3.2.4). Names may be partial paths (trailing dot)
// to read a whole subtree's attributes.
type GetParameterAttributesRequest struct {
	ParameterNames []string `json:"parameter_names"`
}

// ParameterAttribute is one entry in a GetParameterAttributesResponse.
// Notification: 0 off, 1 passive (value rides the next periodic
// Inform), 2 active (the CPE informs immediately on change); 3-6 are
// the Amendment 4 forced variants.
type ParameterAttribute struct {
	Name         string   `json:"name"`
	Notification int      `json:"notification"`
	AccessList   []string `json:"access_list,omitempty"`
}

// GetParameterAttributesResponse is the CPE to ACS response payload.
type GetParameterAttributesResponse struct {
	Parameters []ParameterAttribute `json:"parameters"`
}

// SetParameterAttribute is one entry in a SetParameterAttributesRequest.
// The Change flags are TR-069's way of updating notification and access
// list independently: false leaves that half untouched on the CPE.
type SetParameterAttribute struct {
	Name               string   `json:"name"`
	NotificationChange bool     `json:"notification_change"`
	Notification       int      `json:"notification"`
	AccessListChange   bool     `json:"access_list_change"`
	AccessList         []string `json:"access_list,omitempty"`
}

// SetParameterAttributesRequest is the ACS to CPE SetParameterAttributes
// payload (TR-069 A.3.2.3). This is the value-change subscription
// lever on TR-069: setting Notification 1 or 2 on a parameter makes
// the CPE report its changes through the existing Inform pipeline.
type SetParameterAttributesRequest struct {
	Parameters []SetParameterAttribute `json:"parameters"`
}

// SetParameterAttributesResponse is the CPE to ACS response payload (empty).
type SetParameterAttributesResponse struct{}
