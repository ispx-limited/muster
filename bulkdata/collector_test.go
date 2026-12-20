package bulkdata_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ispx-limited/muster/bulkdata"
)

var testDevice = bulkdata.Device{
	ID:           "2b0293e4-549d-4af4-9a0b-cf41a558cee0",
	OUI:          "0000C5",
	SerialNumber: "SN1",
}

// stubAuth accepts exactly one credential pair.
type stubAuth struct{ user, pass string }

func (a stubAuth) Authenticate(_ context.Context, u, p string) (bulkdata.Device, bool) {
	if u == a.user && p == a.pass {
		return testDevice, true
	}
	return bulkdata.Device{}, false
}

type capturingSink struct {
	mu      sync.Mutex
	calls   int
	entries []bulkdata.Entry[bulkdata.Parameter]
	err     error
}

func (s *capturingSink) Publish(_ context.Context, _ bulkdata.Device, _ string, e []bulkdata.Entry[bulkdata.Parameter]) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.entries = append(s.entries, e...)
	return s.err
}

func newHandler(auth bulkdata.Authenticator, sink bulkdata.Sink[bulkdata.Parameter], limits bulkdata.Limits) *bulkdata.Handler[bulkdata.Parameter] {
	return &bulkdata.Handler[bulkdata.Parameter]{Auth: auth, Sink: sink, Limits: limits}
}

func post(h http.Handler, body string, user, pass string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const oneReport = `{"Report":[{"CollectionTime":1755777600,"InternetGatewayDevice.WANDevice.1.WANEthernetInterfaceConfig.Stats.BytesSent":"12"}]}`

// A collector wired up without a credential store must reject every
// report rather than accept anonymous ones.
func TestDefaultsToDenyingEverything(t *testing.T) {
	sink := &capturingSink{}
	h := &bulkdata.Handler[bulkdata.Parameter]{Sink: sink}
	rec := post(h, oneReport, "someone", "something")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401 with no Authenticator configured", rec.Code)
	}
	if sink.calls != 0 {
		t.Error("an unauthenticated report reached the sink")
	}
}

func TestAcceptsAnAuthenticatedReport(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})
	rec := post(h, oneReport, "cpe-1", "secret")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if sink.calls != 1 || len(sink.entries) != 1 {
		t.Fatalf("sink calls=%d entries=%d", sink.calls, len(sink.entries))
	}
	if got := sink.entries[0].Params; len(got) != 1 ||
		got[0].Path != "InternetGatewayDevice.WANDevice.1.WANEthernetInterfaceConfig.Stats.BytesSent" {
		t.Errorf("params = %+v", got)
	}
}

// The query string is where TR-157 RequestURIParameter puts OUI and
// serial. It is a correlation hint and must never stand in for a
// credential.
func TestRequestURIIsNotIdentity(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})

	req := httptest.NewRequest(http.MethodPost,
		"/?OUI=0000C5&SerialNumber=SN1&ProductClass=NVG578LX", strings.NewReader(oneReport))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401: a request URI naming a device is not a credential", rec.Code)
	}
	if sink.calls != 0 {
		t.Error("a report identified only by its query string reached the sink")
	}
}

// A wrong password and an unknown user get the same answer, so the
// endpoint cannot be used to enumerate the fleet.
func TestBadCredentialIsIndistinguishableFromUnknownOne(t *testing.T) {
	h := newHandler(stubAuth{"cpe-1", "secret"}, &capturingSink{}, bulkdata.Limits{})
	wrongPass := post(h, oneReport, "cpe-1", "wrong")
	unknownUser := post(h, oneReport, "nobody", "secret")

	if wrongPass.Code != http.StatusUnauthorized || unknownUser.Code != http.StatusUnauthorized {
		t.Fatalf("codes = %d and %d, want both 401", wrongPass.Code, unknownUser.Code)
	}
	if wrongPass.Body.String() != unknownUser.Body.String() {
		t.Errorf("bodies differ: %q vs %q", wrongPass.Body.String(), unknownUser.Body.String())
	}
}

func TestRejectsNonPost(t *testing.T) {
	h := newHandler(stubAuth{"cpe-1", "secret"}, &capturingSink{}, bulkdata.Limits{})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth("cpe-1", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("code = %d, want 405", rec.Code)
	}
}

func TestRejectsOversizedReport(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{MaxBodyBytes: 64})
	rec := post(h, `{"Report":[{"CollectionTime":1,"a.b":"`+strings.Repeat("x", 500)+`"}]}`, "cpe-1", "secret")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("code = %d, want 413", rec.Code)
	}
	if sink.calls != 0 {
		t.Error("an oversized report reached the sink")
	}
}

func TestRejectsSomethingThatIsNotAReport(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})
	rec := post(h, `{"hello":"world"}`, "cpe-1", "secret")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
	if sink.calls != 0 {
		t.Error("a non-report reached the sink")
	}
}

// The buffer a device keeps means a returning collector sees the same
// collections again. Storing them twice is the failure this prevents.
func TestARedeliveredCollectionIsStoredOnce(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})

	if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusNoContent {
		t.Fatalf("first: %d", rec.Code)
	}
	if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusNoContent {
		t.Fatalf("redelivery must still be accepted, got %d", rec.Code)
	}
	if len(sink.entries) != 1 {
		t.Errorf("entries = %d, want the repeat dropped", len(sink.entries))
	}
}

// A device over its rate gets 429, which leaves the report in its buffer
// rather than losing it.
func TestRateLimitsPerDevice(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink,
		bulkdata.Limits{ReportsPerMinute: 1, BurstReports: 1})

	reports := []string{
		`{"Report":[{"CollectionTime":10,"a.b":"1"}]}`,
		`{"Report":[{"CollectionTime":20,"a.b":"2"}]}`,
		`{"Report":[{"CollectionTime":30,"a.b":"3"}]}`,
	}
	codes := make([]int, 0, len(reports))
	for _, r := range reports {
		codes = append(codes, post(h, r, "cpe-1", "secret").Code)
	}
	if codes[0] != http.StatusNoContent {
		t.Fatalf("first report = %d, want 204", codes[0])
	}
	if codes[len(codes)-1] != http.StatusTooManyRequests {
		t.Errorf("codes = %v, want the burst exhausted and a 429 at the end", codes)
	}
}

// A sink that cannot take the report must not be answered with success:
// the device would drop it.
func TestSinkFailureIsNotAcknowledged(t *testing.T) {
	sink := &capturingSink{err: context.DeadlineExceeded}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})
	rec := post(h, oneReport, "cpe-1", "secret")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("code = %d, want 503 so the device keeps the report", rec.Code)
	}
}

// A long outage produces a long backlog. The newest collections are the
// ones worth keeping.
func TestCapsABacklogKeepingTheNewest(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink,
		bulkdata.Limits{EntriesPerReport: 2})

	var b strings.Builder
	b.WriteString(`{"Report":[`)
	for i := 1; i <= 5; i++ {
		if i > 1 {
			b.WriteString(",")
		}
		b.WriteString(`{"CollectionTime":`)
		b.WriteString(string(rune('0' + i)))
		b.WriteString(`,"a.b":"v"}`)
	}
	b.WriteString(`]}`)

	if rec := post(h, b.String(), "cpe-1", "secret"); rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d", rec.Code)
	}
	if len(sink.entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(sink.entries))
	}
	if got := sink.entries[1].CollectedAt.Unix(); got != 5 {
		t.Errorf("newest kept CollectionTime = %d, want 5", got)
	}
}

// Everything above drives the handler in process. This one runs the
// Server on a real socket and talks to it with a real client, so the
// listener, the challenge header and the status codes are exercised the
// way a device would meet them.
func TestOverARealSocket(t *testing.T) {
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})
	srv := httptest.NewServer(h)
	defer srv.Close()

	// No credential: a challenge naming the realm, and nothing stored.
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(oneReport))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("anonymous POST = %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get("WWW-Authenticate"); !strings.Contains(got, "Basic realm=") {
		t.Errorf("WWW-Authenticate = %q, want a Basic challenge", got)
	}

	// With the credential.
	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(oneReport))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("cpe-1", "secret")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent {
		t.Errorf("authenticated POST = %d, want 204", resp2.StatusCode)
	}
	if sink.calls != 1 {
		t.Errorf("sink calls = %d, want 1", sink.calls)
	}
}

// A report the sink could not take is retried by the device, and the
// retry must be stored: the mark moved past its collections before the
// publish failed, so it is put back.
func TestARetryAfterASinkFailureIsStored(t *testing.T) {
	sink := &capturingSink{err: context.DeadlineExceeded}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})
	if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("first: %d, want 503", rec.Code)
	}
	sink.err = nil
	if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusNoContent {
		t.Fatalf("retry: %d, want 204", rec.Code)
	}
	// The failed attempt reached the sink too (it records before
	// failing); the retry is the second.
	if sink.calls != 2 || len(sink.entries) != 2 {
		t.Fatalf("calls = %d, entries = %d: the retry was taken for a repeat", sink.calls, len(sink.entries))
	}
}
