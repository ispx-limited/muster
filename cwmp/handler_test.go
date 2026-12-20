package cwmp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
	"github.com/ispx-limited/muster/cwmp/rpc"
	"github.com/ispx-limited/muster/cwmp/soap"
)

const ns = "urn:dslforum-org:cwmp-1-2"

func informBody(serial string, codes ...string) string {
	if len(codes) == 0 {
		codes = []string{"2 PERIODIC"}
	}
	var events strings.Builder
	for _, c := range codes {
		fmt.Fprintf(&events, `<EventStruct><EventCode>%s</EventCode><CommandKey></CommandKey></EventStruct>`, c)
	}
	return `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="` + ns + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<soap:Header><cwmp:ID soap:mustUnderstand="1">1</cwmp:ID></soap:Header>
<soap:Body><cwmp:Inform>
<DeviceId><Manufacturer>ExampleCo</Manufacturer><OUI>00259E</OUI><ProductClass>Router</ProductClass><SerialNumber>` + serial + `</SerialNumber></DeviceId>
<Event>` + events.String() + `</Event>
<MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-19T12:00:00Z</CurrentTime><RetryCount>0</RetryCount>
<ParameterList><ParameterValueStruct><Name>Device.DeviceInfo.SoftwareVersion</Name><Value xsi:type="xsd:string">1.0</Value></ParameterValueStruct></ParameterList>
</cwmp:Inform></soap:Body></soap:Envelope>`
}

func envelope(cwmpID, inner string) string {
	return `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="` + ns + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><soap:Header><cwmp:ID soap:mustUnderstand="1">` + cwmpID + `</cwmp:ID></soap:Header><soap:Body>` + inner + `</soap:Body></soap:Envelope>`
}

// cpe is a CPE's HTTP side: one client with a cookie jar.
type cpe struct {
	t      *testing.T
	url    string
	client *http.Client
}

func newCPE(t *testing.T, url string) *cpe {
	jar, _ := cookiejar.New(nil)
	return &cpe{t: t, url: url, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
}

func (c *cpe) post(body string) (int, string) {
	c.t.Helper()
	resp, err := c.client.Post(c.url, "text/xml", strings.NewReader(body))
	if err != nil {
		c.t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// cwmpID reads the ID of the RPC in a response body.
func cwmpID(t *testing.T, body string) (id, method string) {
	t.Helper()
	env, err := soap.Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse RPC: %v\n%s", err, body)
	}
	return env.Header.ID, env.Body.Method
}

type recorder struct {
	mu     sync.Mutex
	events []Event
}

func (r *recorder) Emit(_ *Session[struct{}], e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.events))
	for i, e := range r.events {
		out[i] = e.Type()
	}
	return out
}

func (r *recorder) last() Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) == 0 {
		return nil
	}
	return r.events[len(r.events)-1]
}

func serve(t *testing.T, cfg Config[struct{}]) (*Handler[struct{}], *httptest.Server) {
	t.Helper()
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() { h.Shutdown(); srv.Close() })
	return h, srv
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSessionWithOneRPC(t *testing.T) {
	var got *rpc.GetParameterValuesResponse
	var driveErr error
	rec := &recorder{}
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		got, driveErr = Call(ctx, s, &rpc.GetParameterValuesRequest{ParameterNames: []string{"Device.WiFi.Radio.1.Channel"}}, rpc.ParseGetParameterValuesResponse)
		return driveErr
	})
	h, srv := serve(t, Config[struct{}]{Driver: driver, Sink: rec})
	c := newCPE(t, srv.URL)

	if h.InSession("00259E-Router-ABC123") {
		t.Fatal("in session before any Inform")
	}
	code, body := c.post(informBody("ABC123"))
	if code != 200 || !strings.Contains(body, "InformResponse") {
		t.Fatalf("Inform: %d %s", code, body)
	}
	if !h.InSession("00259E-Router-ABC123") {
		t.Error("not in session after the Inform")
	}

	code, body = c.post("")
	if code != 200 {
		t.Fatalf("empty POST: %d %s", code, body)
	}
	id, method := cwmpID(t, body)
	if method != "GetParameterValues" || !strings.Contains(body, "Device.WiFi.Radio.1.Channel") {
		t.Fatalf("expected a GPV, got %s:\n%s", method, body)
	}

	code, body = c.post(envelope(id, `<cwmp:GetParameterValuesResponse><ParameterList><ParameterValueStruct><Name>Device.WiFi.Radio.1.Channel</Name><Value xsi:type="xsd:unsignedInt">36</Value></ParameterValueStruct></ParameterList></cwmp:GetParameterValuesResponse>`))
	if code != http.StatusNoContent {
		t.Fatalf("after the response: %d %s", code, body)
	}
	if driveErr != nil || got == nil || len(got.Parameters) != 1 || got.Parameters[0].Value != "36" {
		t.Fatalf("driver got %+v, %v", got, driveErr)
	}
	waitFor(t, "session to close", func() bool { return h.Sessions() == 0 })
	if h.InSession("00259E-Router-ABC123") {
		t.Error("still in session after the 204")
	}
	if want := "muster.cwmp.session.started,muster.cwmp.session.completed"; strings.Join(rec.types(), ",") != want {
		t.Errorf("events %v, want %s", rec.types(), want)
	}
	if done, ok := rec.last().(SessionCompleted); !ok || done.RequestsSent != 1 {
		t.Errorf("completion = %+v", rec.last())
	}
}

func TestNoRPCsEndsAtOnce(t *testing.T) {
	_, srv := serve(t, Config[struct{}]{Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil })})
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123"))
	if code, _ := c.post(""); code != http.StatusNoContent {
		t.Fatalf("empty POST: %d", code)
	}
}

func TestFaultKeepsSessionUsable(t *testing.T) {
	var faultErr error
	var second *rpc.SetParameterValuesResponse
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, faultErr = s.Do(ctx, &rpc.GetParameterValuesRequest{ParameterNames: []string{"Device.Nope."}})
		var err error
		second, err = Call(ctx, s, &rpc.SetParameterValuesRequest{Parameters: []rpc.ParameterValue{{Name: "Device.X", Value: "1", Type: "xsd:int"}}}, rpc.ParseSetParameterValuesResponse)
		return err
	})
	_, srv := serve(t, Config[struct{}]{Driver: driver})
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123"))
	_, body := c.post("")
	id, _ := cwmpID(t, body)
	_, body = c.post(envelope(id, `<soap:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault><FaultCode>9005</FaultCode><FaultString>Invalid parameter name</FaultString></cwmp:Fault></detail></soap:Fault>`))
	id, method := cwmpID(t, body)
	if method != "SetParameterValues" {
		t.Fatalf("after a fault the driver's next RPC should go out, got %s", method)
	}
	if code, _ := c.post(envelope(id, `<cwmp:SetParameterValuesResponse><Status>0</Status></cwmp:SetParameterValuesResponse>`)); code != http.StatusNoContent {
		t.Fatalf("end: %d", code)
	}
	var f *Fault
	if !errors.As(faultErr, &f) || f.FaultCode != 9005 || f.Method != "GetParameterValues" {
		t.Errorf("fault = %v", faultErr)
	}
	if second == nil || second.Status != 0 {
		t.Errorf("second RPC = %+v", second)
	}
}

func TestCPERequestsBeforeTheEmptyPost(t *testing.T) {
	rec := &recorder{}
	_, srv := serve(t, Config[struct{}]{Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil }), Sink: rec})
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123", "7 TRANSFER COMPLETE"))

	code, body := c.post(envelope("2", `<cwmp:TransferComplete><CommandKey>fw-42</CommandKey><FaultStruct><FaultCode>0</FaultCode><FaultString></FaultString></FaultStruct><StartTime>2026-12-19T12:00:00Z</StartTime><CompleteTime>2026-12-19T12:01:00Z</CompleteTime></cwmp:TransferComplete>`))
	if code != 200 || !strings.Contains(body, "TransferCompleteResponse") {
		t.Fatalf("TransferComplete: %d %s", code, body)
	}
	code, body = c.post(envelope("3", `<cwmp:GetRPCMethods></cwmp:GetRPCMethods>`))
	if code != 200 || !strings.Contains(body, "GetRPCMethodsResponse") {
		t.Fatalf("GetRPCMethods: %d %s", code, body)
	}
	if code, _ := c.post(""); code != http.StatusNoContent {
		t.Fatalf("empty POST: %d", code)
	}
	var tc *TransferCompleted
	for _, e := range rec.events {
		if v, ok := e.(TransferCompleted); ok {
			tc = &v
		}
	}
	if tc == nil || tc.CommandKey != "fw-42" || tc.Autonomous {
		t.Errorf("transfer event = %+v", tc)
	}
}

func TestOnlyAnInformOpensASession(t *testing.T) {
	_, srv := serve(t, Config[struct{}]{Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil })})
	c := newCPE(t, srv.URL)
	code, body := c.post(envelope("1", `<cwmp:TransferComplete><CommandKey>x</CommandKey></cwmp:TransferComplete>`))
	if code != 200 || !strings.Contains(body, "<FaultCode>8001</FaultCode>") {
		t.Fatalf("got %d %s", code, body)
	}
	if code, _ := c.post(""); code != http.StatusBadRequest {
		t.Errorf("empty POST without a session: %d", code)
	}
}

func TestCPEThatNeverAnswers(t *testing.T) {
	rec := &recorder{}
	doErr := make(chan error, 1)
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := s.Do(ctx, &rpc.RebootRequest{})
		doErr <- err
		return err
	})
	h, srv := serve(t, Config[struct{}]{Driver: driver, Sink: rec, CPETimeout: 50 * time.Millisecond})
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123"))
	c.post("")
	waitFor(t, "session to end", func() bool { return h.Sessions() == 0 })
	if err := <-doErr; !errors.Is(err, ErrSessionEnded) {
		t.Errorf("Do err = %v", err)
	}
	waitFor(t, "failed event", func() bool { _, ok := rec.last().(SessionFailed); return ok })
	if f := rec.last().(SessionFailed); !errors.Is(f.Reason, ErrCPETimeout) {
		t.Errorf("reason = %v", f.Reason)
	}
}

func TestSlowDriverIsBounded(t *testing.T) {
	release := make(chan struct{})
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return ctx.Err()
	})
	_, srv := serve(t, Config[struct{}]{Driver: driver, HoldTimeout: 50 * time.Millisecond})
	defer close(release)
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123"))
	start := time.Now()
	if code, _ := c.post(""); code != http.StatusNoContent {
		t.Fatalf("empty POST: %d", code)
	}
	if time.Since(start) > time.Second {
		t.Errorf("held for %v", time.Since(start))
	}
}

func TestNewInformSupersedes(t *testing.T) {
	ended := make(chan error, 1)
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := s.Do(ctx, &rpc.RebootRequest{})
		ended <- err
		return err
	})
	h, srv := serve(t, Config[struct{}]{Driver: driver})
	first := newCPE(t, srv.URL)
	first.post(informBody("ABC123"))
	first.post("")

	second := newCPE(t, srv.URL)
	second.post(informBody("ABC123", "1 BOOT"))
	select {
	case err := <-ended:
		if !errors.Is(err, ErrSessionEnded) {
			t.Errorf("first session's Do = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first session was not ended")
	}
	if n := h.Sessions(); n != 1 {
		t.Errorf("sessions = %d, want 1", n)
	}
}

func TestAdmissionShedsAndKeepsTheBootstrapReserve(t *testing.T) {
	h, err := New(Config[struct{}]{
		Driver:               DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil }),
		MaxConcurrentInforms: 2,
		BootstrapReserve:     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shutdown()
	// Hold the one shared slot.
	h.adm.shared <- struct{}{}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(informBody("A1"))))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("periodic Inform at capacity: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(informBody("A2", "0 BOOTSTRAP"))))
	if rec.Code != http.StatusOK {
		t.Errorf("bootstrap Inform at capacity: %d", rec.Code)
	}
	if len(h.adm.bootstrap) != 0 {
		t.Error("bootstrap slot was not released")
	}
}

func TestAuthentication(t *testing.T) {
	store := memCreds{"00259E-Router-ABC123": {Username: "cpe", Password: "pw"}}
	nonces := auth.NewNonceService([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
	a, err := auth.New[string](auth.Config{Realm: "muster", Digest: true}, auth.StoreVerifier{Store: store}, nonces, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Stop()
	var admitted string
	h, err := New(Config[string]{
		Auth: a,
		Driver: DriverFunc[string](func(_ context.Context, s *Session[string]) error {
			admitted = s.Admission()
			return nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	defer h.Shutdown()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	post := func(body, authorization string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/", strings.NewReader(body))
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}

	resp := post(informBody("ABC123"), "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no credential: %d", resp.StatusCode)
	}
	challenge, err := auth.ParseDigestChallenge(resp.Header.Get("WWW-Authenticate"))
	if err != nil {
		t.Fatal(err)
	}
	resp = post(informBody("ABC123"), auth.ComputeDigestAuth(challenge, "cpe", "wrong", http.MethodPost, "/"))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", resp.StatusCode)
	}
	if resp := post(informBody("ABC123"), auth.ComputeDigestAuth(challenge, "cpe", "pw", http.MethodPost, "/")); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a nonce spent once is refused: %d", resp.StatusCode)
	}
	if challenge, err = auth.ParseDigestChallenge(resp.Header.Get("WWW-Authenticate")); err != nil {
		t.Fatal(err)
	}
	if resp := post(informBody("ABC123"), auth.ComputeDigestAuth(challenge, "cpe", "pw", http.MethodPost, "/")); resp.StatusCode != http.StatusOK {
		t.Fatalf("right password: %d", resp.StatusCode)
	}
	// The rest of the session rides on the cookie.
	if resp := post("", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("empty POST: %d", resp.StatusCode)
	}
	if admitted != "00259E-Router-ABC123" {
		t.Errorf("admission = %q", admitted)
	}
}

type memCreds map[string]auth.Credential

func (m memCreds) DeviceCredential(_ context.Context, id string) (auth.Credential, error) {
	if c, ok := m[id]; ok {
		return c, nil
	}
	return auth.Credential{}, auth.ErrNoCredential
}

func TestRequestLimits(t *testing.T) {
	h, err := New(Config[struct{}]{Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil }), MaxBodySize: 64})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(make([]byte, 65))))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: %d", rec.Code)
	}
}

func TestPanickingDriverEndsOnlyItsSession(t *testing.T) {
	rec := &recorder{}
	h, srv := serve(t, Config[struct{}]{Sink: rec, Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error {
		panic("boom")
	})})
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123"))
	if code, _ := c.post(""); code != http.StatusNoContent {
		t.Fatalf("empty POST: %d", code)
	}
	waitFor(t, "session to end", func() bool { return h.Sessions() == 0 })
	if f, ok := rec.last().(SessionFailed); !ok || !strings.Contains(f.Reason.Error(), "panicked") {
		t.Errorf("last event = %+v", rec.last())
	}
}

// The cookie is asserted as the wire form, because a parser in CPE
// firmware reads the header, not net/http's struct.
func TestCookieIsBare(t *testing.T) {
	h, err := New(Config[struct{}]{Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shutdown()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(informBody("ABC123"))))
	set := rec.Header().Get("Set-Cookie")
	name, rest, _ := strings.Cut(set, "=")
	value, attrs, _ := strings.Cut(rest, ";")
	if name != CookieName || len(value) != 32 || strings.TrimSpace(attrs) != "Path=/" {
		t.Errorf("Set-Cookie = %q, want %s=<id>; Path=/", set, CookieName)
	}
}

func TestDefaultBodyLimitTakesALargeAnswer(t *testing.T) {
	h, _ := New(Config[struct{}]{Driver: DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil })})
	if h.cfg.MaxBodySize < 1<<20 {
		t.Errorf("default body limit %d is below the 380 KiB a real CPE sends", h.cfg.MaxBodySize)
	}
}

// A caller that waits longer for an answer than CPETimeout gets it, and
// so does the session budget.
func TestSlowAnswerWithinTheCallersDeadline(t *testing.T) {
	got := make(chan error, 1)
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_, err := s.Do(ctx, &rpc.GetParameterValuesRequest{ParameterNames: []string{"Device."}})
		got <- err
		return err
	})
	_, srv := serve(t, Config[struct{}]{Driver: driver, CPETimeout: 100 * time.Millisecond, SessionTimeout: 200 * time.Millisecond})
	c := newCPE(t, srv.URL)
	c.post(informBody("ABC123"))
	_, body := c.post("")
	id, _ := cwmpID(t, body)
	// Longer than both CPETimeout and SessionTimeout.
	time.Sleep(600 * time.Millisecond)
	code, _ := c.post(envelope(id, `<cwmp:GetParameterValuesResponse><ParameterList></ParameterList></cwmp:GetParameterValuesResponse>`))
	if code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	if err := <-got; err != nil {
		t.Errorf("Do = %v", err)
	}
}

func TestDrainTurnsInformsAwayAndWaitsForSessions(t *testing.T) {
	release := make(chan struct{})
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		<-release
		return nil
	})
	h, srv := serve(t, Config[struct{}]{Driver: driver})
	busy := newCPE(t, srv.URL)
	busy.post(informBody("ABC123"))
	done := make(chan int, 1)
	go func() { code, _ := busy.post(""); done <- code }()
	waitFor(t, "session held", func() bool { return h.Sessions() == 1 })

	drained := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Drain(ctx)
		close(drained)
	}()
	waitFor(t, "draining", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.draining })
	other := newCPE(t, srv.URL)
	if code, _ := other.post(informBody("XYZ789")); code != http.StatusServiceUnavailable {
		t.Errorf("Inform while draining: %d", code)
	}
	select {
	case <-drained:
		t.Fatal("Drain returned with a session open")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if code := <-done; code != http.StatusNoContent {
		t.Errorf("the session in progress ended with %d", code)
	}
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("Drain did not return after the last session")
	}
}
