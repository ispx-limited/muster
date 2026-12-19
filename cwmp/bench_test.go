package cwmp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ispx-limited/muster/cwmp/rpc"
	"github.com/ispx-limited/muster/cwmp/soap"
)

// BenchmarkSessionWithOneGPV is the engine's cost for a whole session:
// Inform, InformResponse, empty POST, one GetParameterValues and its
// answer, 204. No network; the CPE's side is httptest recorders.
func BenchmarkSessionWithOneGPV(b *testing.B) {
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := Call(ctx, s, &rpc.GetParameterValuesRequest{ParameterNames: []string{"Device.WiFi.Radio.1.Channel"}}, rpc.ParseGetParameterValuesResponse)
		return err
	})
	h, err := New(Config[struct{}]{Driver: driver})
	if err != nil {
		b.Fatal(err)
	}
	defer h.Shutdown()
	inform := informBody("ABC123")
	answer := `<cwmp:GetParameterValuesResponse><ParameterList><ParameterValueStruct><Name>Device.WiFi.Radio.1.Channel</Name><Value xsi:type="xsd:unsignedInt">36</Value></ParameterValueStruct></ParameterList></cwmp:GetParameterValuesResponse>`

	post := func(body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	b.ReportAllocs()
	for b.Loop() {
		rec := post(inform, nil)
		cookie := rec.Result().Cookies()[0]
		rec = post("", cookie)
		env, err := soap.Parse(rec.Body.Bytes())
		if err != nil {
			b.Fatal(err)
		}
		if rec = post(envelope(env.Header.ID, answer), cookie); rec.Code != http.StatusNoContent {
			b.Fatalf("end: %d", rec.Code)
		}
	}
}
