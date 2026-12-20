package cwmp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp/rpc"
)

// These assert what Herder sends, byte for byte where a CPE reads it,
// so that Herder running on this package changes nothing a CPE sees.
// See context/parity-with-herder.md.

func nopDriver() Driver[struct{}] {
	return DriverFunc[struct{}](func(context.Context, *Session[struct{}]) error { return nil })
}

// post sends one request to h with an optional cookie.
func post(h http.Handler, body, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func openSession(t *testing.T, h *Handler[struct{}]) string {
	t.Helper()
	rec := post(h, informBody("ABC123"), "")
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			return c.Value
		}
	}
	t.Fatalf("no session cookie: %d %s", rec.Code, rec.Body)
	return ""
}

func newHandler(t *testing.T, cfg Config[struct{}]) *Handler[struct{}] {
	t.Helper()
	if cfg.Driver == nil {
		cfg.Driver = nopDriver()
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	return h
}

// W1, W2: no cookie on a fault or on the answer to a CPE's own RPC.
func TestNoCookieOnFaultsOrCPERPCAnswers(t *testing.T) {
	h := newHandler(t, Config[struct{}]{})
	id := openSession(t, h)
	for name, body := range map[string]string{
		"GetRPCMethods":    envelope("2", `<cwmp:GetRPCMethods></cwmp:GetRPCMethods>`),
		"TransferComplete": envelope("3", `<cwmp:TransferComplete><CommandKey>k</CommandKey><FaultStruct><FaultCode>0</FaultCode><FaultString></FaultString></FaultStruct><StartTime>2026-12-19T12:00:00Z</StartTime><CompleteTime>2026-12-19T12:00:00Z</CompleteTime></cwmp:TransferComplete>`),
		"unsupported":      envelope("4", `<cwmp:Kick></cwmp:Kick>`),
	} {
		rec := post(h, body, id)
		if rec.Code != http.StatusOK || rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: %d, Set-Cookie %q", name, rec.Code, rec.Header().Get("Set-Cookie"))
		}
		if ct := rec.Header().Get("Content-Type"); ct != `text/xml; charset="utf-8"` {
			t.Errorf("%s: Content-Type %q", name, ct)
		}
	}
}

// W3: the cookie is cleared with Max-Age and Expires both.
func TestCookieClearedWithExpires(t *testing.T) {
	h := newHandler(t, Config[struct{}]{})
	id := openSession(t, h)
	rec := post(h, "", id)
	set := rec.Header().Get("Set-Cookie")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Connection") != "close" ||
		set != CookieName+"=; Path=/; Expires=Thu, 01 Jan 1970 00:00:01 GMT; Max-Age=0" {
		t.Errorf("%d, Connection %q, Set-Cookie %q", rec.Code, rec.Header().Get("Connection"), set)
	}
}

// W4: an empty POST for a session that is gone is a bare 204.
func TestEmptyPostForAGoneSession(t *testing.T) {
	h := newHandler(t, Config[struct{}]{})
	rec := post(h, "", "no-such-session")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Connection") != "close" || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("%d, Connection %q, Set-Cookie %q", rec.Code, rec.Header().Get("Connection"), rec.Header().Get("Set-Cookie"))
	}
	rec = post(h, "", "")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "no active session" {
		t.Errorf("no cookie: %d %q", rec.Code, rec.Body)
	}
}

// W5: a fault is in the CPE's CWMP namespace, or cwmp-1-2 when it used
// another, and a foreign namespace is unsupported before anything else.
func TestFaultEchoesTheNamespace(t *testing.T) {
	h := newHandler(t, Config[struct{}]{})
	body := `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:example:not-cwmp"><soap:Header><cwmp:ID soap:mustUnderstand="1">9</cwmp:ID></soap:Header><soap:Body><cwmp:Inform></cwmp:Inform></soap:Body></soap:Envelope>`
	rec := post(h, body, "")
	if !strings.Contains(rec.Body.String(), `xmlns:cwmp="urn:dslforum-org:cwmp-1-2"`) || !strings.Contains(rec.Body.String(), "<FaultCode>8000</FaultCode>") {
		t.Errorf("%s", rec.Body)
	}
}

// W6, W7: Herder's fault strings.
func TestFaultStrings(t *testing.T) {
	h := newHandler(t, Config[struct{}]{AcceptOutsideSession: true})
	noOUI := strings.Replace(informBody("ABC123"), "<OUI>00259E</OUI>", "<OUI></OUI>", 1)
	noSerial := informBody("")
	atc := envelope("5", `<cwmp:AutonomousTransferComplete><FaultStruct><FaultCode>not-a-number</FaultCode></FaultStruct></cwmp:AutonomousTransferComplete>`)
	adu := envelope("6", `<cwmp:AutonomousDUStateChangeComplete><Results><OpResultStruct><Fault><FaultStruct><FaultCode>not-a-number</FaultCode></FaultStruct></Fault></OpResultStruct></Results></cwmp:AutonomousDUStateChangeComplete>`)
	for body, want := range map[string]string{
		noOUI:    "<FaultString>Missing DeviceId.OUI</FaultString>",
		noSerial: "<FaultString>Missing DeviceId.SerialNumber</FaultString>",
		atc:      "<FaultString>Failed to parse TransferComplete</FaultString>",
		adu:      "<FaultString>Failed to parse DUStateChangeComplete</FaultString>",
	} {
		if rec := post(h, body, ""); !strings.Contains(rec.Body.String(), want) {
			t.Errorf("want %s in:\n%s", want, rec.Body)
		}
	}
}

// W8: an Inform while draining.
func TestDrainingText(t *testing.T) {
	h := newHandler(t, Config[struct{}]{})
	h.mu.Lock()
	h.draining = true
	h.mu.Unlock()
	rec := post(h, informBody("ABC123"), "")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" || strings.TrimSpace(rec.Body.String()) != "instance is shutting down" {
		t.Errorf("%d %q %q", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}

// T1: the session lives as long as the CPE keeps sending requests
// within the TTL, however long that is in all.
func TestSlidingTTL(t *testing.T) {
	h := newHandler(t, Config[struct{}]{SessionTTL: 150 * time.Millisecond})
	id := openSession(t, h)
	for i := 0; i < 5; i++ {
		time.Sleep(80 * time.Millisecond)
		if rec := post(h, envelope("2", `<cwmp:GetRPCMethods></cwmp:GetRPCMethods>`), id); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	if !h.InSession("00259E-Router-ABC123") {
		t.Fatal("session ended while the CPE kept talking")
	}
	time.Sleep(250 * time.Millisecond)
	if h.InSession("00259E-Router-ABC123") {
		t.Error("session outlived its TTL")
	}
}

// W10: a CPE whose request was held and then dropped carries on with
// its next request.
func TestAHeldRequestDroppedByTheCPE(t *testing.T) {
	release := make(chan struct{})
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		<-release
		_, err := s.Do(ctx, &rpc.RebootRequest{})
		return err
	})
	h := newHandler(t, Config[struct{}]{Driver: driver})
	id := openSession(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: id})
	done := make(chan struct{})
	go func() { h.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel() // the CPE's HTTP client gave up
	<-done
	if !h.InSession("00259E-Router-ABC123") {
		t.Fatal("the session ended with the dropped request")
	}

	go func() { time.Sleep(50 * time.Millisecond); close(release) }()
	rec := post(h, "", id)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "cwmp:Reboot") {
		t.Errorf("the next request should carry the RPC: %d %s", rec.Code, rec.Body)
	}
}

// A1 and A3: with AcceptOutsideSession, a CPE's own RPC is answered
// without a session, and a request with a stale cookie is not challenged
// before it is read.
func TestAcceptOutsideSession(t *testing.T) {
	tc := envelope("7", `<cwmp:TransferComplete><CommandKey>fw-1</CommandKey><FaultStruct><FaultCode>0</FaultCode><FaultString></FaultString></FaultStruct><StartTime>2026-12-19T12:00:00Z</StartTime><CompleteTime>2026-12-19T12:00:00Z</CompleteTime></cwmp:TransferComplete>`)

	strict := newHandler(t, Config[struct{}]{})
	if rec := post(strict, tc, ""); !strings.Contains(rec.Body.String(), "<FaultCode>8001</FaultCode>") {
		t.Errorf("default: %s", rec.Body)
	}

	rec2 := &recorder{}
	open := newHandler(t, Config[struct{}]{AcceptOutsideSession: true, Sink: rec2})
	rec := post(open, tc, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "TransferCompleteResponse") || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("accepted: %d %s", rec.Code, rec.Body)
	}
	if ev, ok := rec2.last().(TransferCompleted); !ok || ev.CommandKey != "fw-1" {
		t.Errorf("event = %+v", rec2.last())
	}
}

// A5: with ContinueOnEmptyAnswer, an empty POST in place of an answer
// leaves the session to the driver.
func TestContinueOnEmptyAnswer(t *testing.T) {
	got := make(chan error, 2)
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := s.Do(ctx, &rpc.GetRPCMethodsRequest{})
		got <- err
		_, err = s.Do(ctx, &rpc.RebootRequest{})
		got <- err
		return nil
	})
	h := newHandler(t, Config[struct{}]{Driver: driver, ContinueOnEmptyAnswer: true})
	id := openSession(t, h)
	if rec := post(h, "", id); !strings.Contains(rec.Body.String(), "cwmp:GetRPCMethods") {
		t.Fatalf("first RPC: %s", rec.Body)
	}
	rec := post(h, "", id)
	if err := <-got; err != ErrNoAnswer {
		t.Errorf("Do = %v, want ErrNoAnswer", err)
	}
	if !strings.Contains(rec.Body.String(), "cwmp:Reboot") {
		t.Errorf("the session should carry on: %d %s", rec.Code, rec.Body)
	}
}
