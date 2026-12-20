package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A report from the lab ARRIS NVG578LX's Bulk Data profile, NameValuePair
// with a Unix-Epoch timestamp, trimmed to three parameters.
const arrisReport = `{"Report":[{"CollectionTime":1766236800,` +
	`"InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Channel":"6",` +
	`"InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.TotalAssociations":"3",` +
	`"InternetGatewayDevice.LANDevice.1.X_0000C5_WLANStats.1.Noise":"-92"}]}`

func TestBulkDataReportBecomesAnEvent(t *testing.T) {
	r := newRig(t)
	bulk := httptest.NewServer(r.app.BulkData)
	defer bulk.Close()
	sub := r.app.Bus.Subscribe([]string{"muster.bulkdata.*"}, "", 4)
	defer sub.Close()

	post := func(user, pass, path string) int {
		req, _ := http.NewRequest(http.MethodPost, bulk.URL+path, strings.NewReader(arrisReport))
		req.SetBasicAuth(user, pass)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// No credential for the device yet: refused, and nothing published.
	if code := post(deviceID, "bulk-secret", "/bulkdata"); code != http.StatusUnauthorized {
		t.Fatalf("before the credential: %d", code)
	}
	if code, _ := r.call(http.MethodPut, "/v1/cwmp/devices/"+deviceID+"/credential", adminToken,
		map[string]string{"username": "cpe", "password": "acs-secret", "bulkdata_password": "bulk-secret"}); code != http.StatusNoContent {
		t.Fatalf("set credential: %d", code)
	}
	if code := post(deviceID, "acs-secret", "/bulkdata"); code != http.StatusUnauthorized {
		t.Fatalf("the CWMP password is not the bulk data password: %d", code)
	}
	if code := post(deviceID, "bulk-secret", "/bulkdata"); code != http.StatusNoContent {
		t.Fatalf("report: %d", code)
	}

	var ev struct {
		Type    string `json:"type"`
		Subject string `json:"subject"`
		Data    struct {
			DeviceID    string `json:"device_id"`
			CollectedAt string `json:"collected_at"`
			Device      struct {
				OUI          string `json:"oui"`
				SerialNumber string `json:"serial_number"`
			} `json:"device"`
			Parameters []struct{ Name, Value string } `json:"parameters"`
		} `json:"data"`
	}
	select {
	case e := <-sub.Events():
		if err := json.Unmarshal(e.JSON, &ev); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	if ev.Type != "muster.bulkdata.report" || ev.Subject != deviceID || ev.Data.DeviceID != deviceID {
		t.Fatalf("event = %+v", ev)
	}
	if ev.Data.Device.OUI != "00259E" || ev.Data.Device.SerialNumber != "ABC123" {
		t.Errorf("device = %+v", ev.Data.Device)
	}
	if ev.Data.CollectedAt != "2025-12-20T13:20:00Z" {
		t.Errorf("collected_at = %q", ev.Data.CollectedAt)
	}
	if len(ev.Data.Parameters) != 3 || ev.Data.Parameters[0].Name != "InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Channel" || ev.Data.Parameters[0].Value != "6" {
		t.Errorf("parameters = %+v", ev.Data.Parameters)
	}

	// The same collection again is a retransmission: accepted, not
	// published twice.
	if code := post(deviceID, "bulk-secret", "/bulkdata"); code != http.StatusNoContent {
		t.Fatalf("retransmission: %d", code)
	}
	select {
	case e := <-sub.Events():
		t.Fatalf("a retransmission was published: %s", e.JSON)
	case <-time.After(200 * time.Millisecond):
	}
}
