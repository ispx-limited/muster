package inform

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ispx-limited/muster/cwmp/soap"
)

// benchInform is a periodic Inform from a residential gateway: the
// forced Inform parameters and a typical set of extras, 24 in all.
func benchInform() []byte {
	var params strings.Builder
	names := []string{
		"Device.RootDataModelVersion",
		"Device.DeviceInfo.HardwareVersion",
		"Device.DeviceInfo.SoftwareVersion",
		"Device.DeviceInfo.ProvisioningCode",
		"Device.ManagementServer.ParameterKey",
		"Device.ManagementServer.ConnectionRequestURL",
		"Device.ManagementServer.AliasBasedAddressing",
		"Device.IP.Interface.1.IPv4Address.1.IPAddress",
	}
	for i := 0; len(names) < 24; i++ {
		names = append(names, fmt.Sprintf("Device.WiFi.Radio.%d.Stats.Noise", i+1))
	}
	for _, n := range names {
		fmt.Fprintf(&params, `<ParameterValueStruct><Name>%s</Name><Value xsi:type="xsd:string">value-for-%s</Value></ParameterValueStruct>`, n, n)
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:soap-enc="http://schemas.xmlsoap.org/soap/encoding/" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:cwmp="urn:dslforum-org:cwmp-1-2">
<soap:Header><cwmp:ID soap:mustUnderstand="1">1234</cwmp:ID></soap:Header>
<soap:Body><cwmp:Inform>
<DeviceId><Manufacturer>ExampleCo</Manufacturer><OUI>00259E</OUI><ProductClass>Router</ProductClass><SerialNumber>ABC123456</SerialNumber></DeviceId>
<Event soap-enc:arrayType="cwmp:EventStruct[1]"><EventStruct><EventCode>2 PERIODIC</EventCode><CommandKey></CommandKey></EventStruct></Event>
<MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-19T12:00:00Z</CurrentTime><RetryCount>0</RetryCount>
<ParameterList soap-enc:arrayType="cwmp:ParameterValueStruct[24]">` + params.String() + `</ParameterList>
</cwmp:Inform></soap:Body></soap:Envelope>`)
}

// BenchmarkInformToResponse is the work of answering one Inform: parse
// the envelope, parse the Inform, write the InformResponse.
func BenchmarkInformToResponse(b *testing.B) {
	body := benchInform()
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		env, err := soap.Parse(body)
		if err != nil {
			b.Fatal(err)
		}
		req, err := ParseInform(env.Body.InnerXML)
		if err != nil {
			b.Fatal(err)
		}
		if len(req.ParameterList) != 24 {
			b.Fatalf("parameters = %d, want 24", len(req.ParameterList))
		}
		if _, err := MarshalInformResponse(env.Header.ID, env.CWMPNamespace()); err != nil {
			b.Fatal(err)
		}
	}
}
