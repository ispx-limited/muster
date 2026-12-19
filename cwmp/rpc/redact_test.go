package rpc

import (
	"strings"
	"testing"
)

func TestRedactXML_PasswordRedacted(t *testing.T) {
	xml := `<ParameterValueStruct>
		<Name>Device.ManagementServer.Password</Name>
		<Value xsi:type="xsd:string">supersecret</Value>
	</ParameterValueStruct>`

	result := RedactXML(xml)
	if strings.Contains(result, "supersecret") {
		t.Error("password value should be redacted")
	}
	if !strings.Contains(result, "[REDACTED]") {
		t.Error("should contain [REDACTED]")
	}
	// Parameter name should still be visible.
	if !strings.Contains(result, "Device.ManagementServer.Password") {
		t.Error("parameter name should not be redacted")
	}
}

func TestRedactXML_NonSensitiveUnchanged(t *testing.T) {
	xml := `<ParameterValueStruct>
		<Name>Device.DeviceInfo.SoftwareVersion</Name>
		<Value xsi:type="xsd:string">1.0.0</Value>
	</ParameterValueStruct>`

	result := RedactXML(xml)
	if !strings.Contains(result, "1.0.0") {
		t.Error("non-sensitive value should not be redacted")
	}
}

func TestRedactXML_MultipleParams(t *testing.T) {
	xml := `<ParameterValueStruct>
		<Name>Device.ManagementServer.ConnectionRequestPassword</Name>
		<Value>secret1</Value>
	</ParameterValueStruct>
	<ParameterValueStruct>
		<Name>Device.DeviceInfo.SoftwareVersion</Name>
		<Value>1.0.0</Value>
	</ParameterValueStruct>
	<ParameterValueStruct>
		<Name>Device.Security.SharedSecret</Name>
		<Value>secret2</Value>
	</ParameterValueStruct>`

	result := RedactXML(xml)
	if strings.Contains(result, "secret1") {
		t.Error("ConnectionRequestPassword should be redacted")
	}
	if strings.Contains(result, "secret2") {
		t.Error("SharedSecret should be redacted")
	}
	if !strings.Contains(result, "1.0.0") {
		t.Error("SoftwareVersion should not be redacted")
	}
}

func TestRedactXML_CaseInsensitive(t *testing.T) {
	xml := `<ParameterValueStruct>
		<Name>Device.ManagementServer.PASSWORD</Name>
		<Value>secret</Value>
	</ParameterValueStruct>`

	result := RedactXML(xml)
	if strings.Contains(result, "secret") {
		t.Error("uppercase PASSWORD should also be redacted")
	}
}

func TestRedactXML_KeyPattern(t *testing.T) {
	xml := `<ParameterValueStruct>
		<Name>Device.Security.X_PrivateKey</Name>
		<Value>keydata</Value>
	</ParameterValueStruct>`

	result := RedactXML(xml)
	if strings.Contains(result, "keydata") {
		t.Error("*Key* pattern should match PrivateKey")
	}
}
