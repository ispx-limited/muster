package rpc

import (
	"fmt"
	"strings"
	"testing"
)

// BenchmarkMarshalGetParameterValues writes a GPV for 32 names, the
// batch size a session reads in.
func BenchmarkMarshalGetParameterValues(b *testing.B) {
	names := make([]string, 32)
	for i := range names {
		names[i] = fmt.Sprintf("Device.WiFi.AccessPoint.%d.AssociatedDevice.", i+1)
	}
	req := &GetParameterValuesRequest{ParameterNames: names}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := MarshalGetParameterValues("1234", "urn:dslforum-org:cwmp-1-2", req); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkParseGetParameterValuesResponse reads a GPV response of 200
// parameters, a subtree such as a radio's associated devices.
func BenchmarkParseGetParameterValuesResponse(b *testing.B) {
	var inner strings.Builder
	inner.WriteString(`<ParameterList xmlns:soap-enc="http://schemas.xmlsoap.org/soap/encoding/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" soap-enc:arrayType="cwmp:ParameterValueStruct[200]">`)
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&inner, `<ParameterValueStruct><Name>Device.WiFi.AccessPoint.1.AssociatedDevice.%d.SignalStrength</Name><Value xsi:type="xsd:int">-%d</Value></ParameterValueStruct>`, i+1, 40+i%40)
	}
	inner.WriteString(`</ParameterList>`)
	body := []byte(inner.String())
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		resp, err := ParseGetParameterValuesResponse(body)
		if err != nil {
			b.Fatal(err)
		}
		if len(resp.Parameters) != 200 {
			b.Fatalf("parameters = %d", len(resp.Parameters))
		}
	}
}
