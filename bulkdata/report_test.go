package bulkdata_test

import (
	"testing"
	"time"

	"github.com/ispx-limited/muster/bulkdata"
)

func TestDecodeBulkDataReportBothFormats(t *testing.T) {
	hierarchy := `{"Report":[{"CollectionTime":1755777600,"Device":{"Ethernet":{"Interface":{"1":{"Stats":{"BytesSent":"1834592811","BytesReceived":4096}}}}}}]}`
	entries, ok := decode(hierarchy, 100)
	if !ok || len(entries) != 1 {
		t.Fatalf("ObjectHierarchy: ok=%v entries=%d", ok, len(entries))
	}
	e := entries[0]
	if !e.CollectedAt.Equal(time.Unix(1755777600, 0)) {
		t.Errorf("CollectedAt = %v", e.CollectedAt)
	}
	if len(e.Params) != 2 ||
		e.Params[0].Path != "Device.Ethernet.Interface.1.Stats.BytesReceived" || e.Params[0].Value != "4096" ||
		e.Params[1].Path != "Device.Ethernet.Interface.1.Stats.BytesSent" || e.Params[1].Value != "1834592811" {
		t.Errorf("params = %+v", e.Params)
	}

	nvp := `{"Report":[{"CollectionTime":"2026-08-21T12:00:00Z","Device.DeviceInfo.UpTime":"42","Cause":"noise"}]}`
	entries, ok = decode(nvp, 100)
	if !ok || len(entries) != 1 {
		t.Fatalf("NameValuePair: ok=%v entries=%d", ok, len(entries))
	}
	e = entries[0]
	if e.CollectedAt.Format(time.RFC3339) != "2026-08-21T12:00:00Z" {
		t.Errorf("ISO CollectedAt = %v", e.CollectedAt)
	}
	if len(e.Params) != 1 || e.Params[0].Path != "Device.DeviceInfo.UpTime" || e.Params[0].Value != "42" {
		t.Errorf("params = %+v (a bare-name member is not a parameter)", e.Params)
	}
}

func TestDecodeBulkDataReportRejectsNonReports(t *testing.T) {
	for _, data := range []string{
		``, `plain text`, `{"Device.X":"1"}`, `[1,2]`, `{"Report":"no"}`,
	} {
		if _, ok := decode(data, 100); ok {
			t.Errorf("%q decoded as a bulk data report", data)
		}
	}
	// Several retained collections, oldest first, and a parameter cap.
	entries, ok := decode(`{"Report":[{"CollectionTime":1,"Device.A":"1","Device.B":"2","Device.C":"3"},{"CollectionTime":2,"Device.A":"4"}]}`, 2)
	if !ok || len(entries) != 2 || len(entries[0].Params) != 2 || len(entries[1].Params) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	// A report with no samples is still a report.
	if entries, ok := decode(`{"Report":[]}`, 2); !ok || len(entries) != 0 {
		t.Fatalf("empty report: ok=%v entries=%v", ok, entries)
	}
}

func decode(data string, maxParams int) ([]bulkdata.Entry[bulkdata.Parameter], bool) {
	return bulkdata.Decode(data, maxParams, bulkdata.NewParameter, bulkdata.PathOf)
}

// hostParam is a host's own parameter type, carrying a field a report
// does not.
type hostParam struct {
	Path, Value, Kind string
}

func TestDecodeIntoAHostType(t *testing.T) {
	report := `{"Report":[{"CollectionTime":1,"Device.B":"2","Device":{"A":"1"}}]}`
	entries, ok := bulkdata.Decode(report, 10,
		func(path, value string) hostParam { return hostParam{Path: path, Value: value, Kind: "string"} },
		func(p *hostParam) string { return p.Path })
	if !ok || len(entries) != 1 {
		t.Fatalf("ok=%v entries=%d", ok, len(entries))
	}
	got := entries[0].Params
	if len(got) != 2 || got[0] != (hostParam{"Device.A", "1", "string"}) || got[1] != (hostParam{"Device.B", "2", "string"}) {
		t.Fatalf("params = %+v", got)
	}
}

// An ARRIS NVG578LX's report ends with the NUL that terminated it as a C
// string, inside the Content-Length.
func TestDecodeToleratesATrailingNUL(t *testing.T) {
	report := "{\"Report\":[{\n \"CollectionTime\": 1797772545,\n \"InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Channel\": 1\n}]} \x00"
	entries, ok := decode(report, 10)
	if !ok || len(entries) != 1 || len(entries[0].Params) != 1 || entries[0].Params[0].Value != "1" {
		t.Fatalf("ok=%v entries=%+v", ok, entries)
	}
}

// An Arcadyan VRV9517 ends every object and array with a comma and names
// the collection time ReportTimestamp.
func TestDecodeTrailingCommas(t *testing.T) {
	report := "{\n\t\"Report\" : [\n\t\t{\n\t\t\t\"ReportTimestamp\" : 1797814006,\n" +
		"\t\t\t\"Device.WiFi.Radio.1.Channel\" : 6,\n" +
		"\t\t\t\"Device.WiFi.SSID.1.SSID\" : \"a, b ,}\",\n" +
		"\t\t},\n\t],\n}\r\n"
	entries, ok := bulkdata.Decode(report, 100, bulkdata.NewParameter, bulkdata.PathOf)
	if !ok || len(entries) != 1 {
		t.Fatalf("decode: %v %v", ok, entries)
	}
	e := entries[0]
	if e.CollectedAt.Unix() != 1797814006 {
		t.Errorf("collected at %v", e.CollectedAt)
	}
	got := map[string]string{}
	for _, p := range e.Params {
		got[p.Path] = p.Value
	}
	if len(got) != 2 || got["Device.WiFi.Radio.1.Channel"] != "6" || got["Device.WiFi.SSID.1.SSID"] != "a, b ,}" {
		t.Errorf("params %v", got)
	}
	if _, ok := bulkdata.Decode("{\"Report\": [ {\"a\": 1,, } ]}", 100, bulkdata.NewParameter, bulkdata.PathOf); ok {
		t.Error("a report broken otherwise was read")
	}
}
