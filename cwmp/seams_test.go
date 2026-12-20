package cwmp

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp/rpc"
)

// memRelay joins instances in one process, as a host's transport would.
type memRelay struct {
	mu        sync.Mutex
	instances []*Handler[struct{}]
}

func (m *memRelay) Forward(ctx context.Context, id string, req ForwardedRequest) (ForwardedResponse, bool, error) {
	m.mu.Lock()
	all := append([]*Handler[struct{}](nil), m.instances...)
	m.mu.Unlock()
	for _, h := range all {
		if resp, ok := h.ServeForwarded(ctx, id, req); ok {
			return resp, true, nil
		}
	}
	return ForwardedResponse{}, false, nil
}

func (m *memRelay) Started(_ context.Context, device, id string) {
	m.mu.Lock()
	all := append([]*Handler[struct{}](nil), m.instances...)
	m.mu.Unlock()
	for _, h := range all {
		h.SessionStartedElsewhere(device, id)
	}
}

func TestSessionAcrossInstances(t *testing.T) {
	relay := &memRelay{}
	got := make(chan error, 1)
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := Call(ctx, s, &rpc.GetRPCMethodsRequest{}, rpc.ParseGetRPCMethodsResponse)
		got <- err
		return err
	})
	a := newHandler(t, Config[struct{}]{Driver: driver, Relay: relay})
	b := newHandler(t, Config[struct{}]{Driver: driver, Relay: relay})
	relay.instances = []*Handler[struct{}]{a, b}

	id := openSession(t, a)
	// Every later request lands on the other instance.
	rec := post(b, "", id)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "cwmp:GetRPCMethods") {
		t.Fatalf("forwarded empty POST: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != `text/xml; charset="utf-8"` {
		t.Errorf("headers lost on the way back: %q", ct)
	}
	rec = post(b, envelope("1", `<cwmp:GetRPCMethodsResponse><MethodList><string>Reboot</string></MethodList></cwmp:GetRPCMethodsResponse>`), id)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("forwarded answer: %d %s", rec.Code, rec.Body)
	}
	if err := <-got; err != nil {
		t.Errorf("driver: %v", err)
	}
	if b.Sessions() != 0 {
		t.Error("the other instance opened a session of its own")
	}
	// A session no instance holds is a session that is gone.
	if rec := post(b, "", "nobody-holds-this"); rec.Code != http.StatusNoContent {
		t.Errorf("unknown session: %d", rec.Code)
	}
}

func TestNewSessionElsewhereEndsTheOld(t *testing.T) {
	relay := &memRelay{}
	ended := make(chan error, 1)
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := s.Do(ctx, &rpc.RebootRequest{})
		ended <- err
		return err
	})
	a := newHandler(t, Config[struct{}]{Driver: driver, Relay: relay})
	b := newHandler(t, Config[struct{}]{Driver: driver, Relay: relay})
	relay.instances = []*Handler[struct{}]{a, b}

	id := openSession(t, a)
	go post(a, "", id)
	time.Sleep(50 * time.Millisecond)
	openSession(t, b)
	select {
	case err := <-ended:
		if err != ErrSessionEnded {
			t.Errorf("old session's Do = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the old session was not ended")
	}
	if !b.InSession("00259E-Router-ABC123") || a.InSession("00259E-Router-ABC123") {
		t.Error("the new session should be the only one")
	}
}

func TestOnInformCanRefuse(t *testing.T) {
	rec := &recorder{}
	h := newHandler(t, Config[struct{}]{Sink: rec, OnInform: func(w http.ResponseWriter, r *http.Request, s *Session[struct{}]) bool {
		if s.Device().SerialNumber == "OVER-CAP" {
			w.Header().Set("Content-Type", "text/xml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("<refused/>"))
			return false
		}
		return true
	}})
	resp := post(h, informBody("OVER-CAP"), "")
	if resp.Body.String() != "<refused/>" || resp.Header().Get("Set-Cookie") != "" {
		t.Errorf("refusal: %q %q", resp.Body, resp.Header().Get("Set-Cookie"))
	}
	if h.Sessions() != 0 || len(rec.events) != 0 {
		t.Errorf("a refused Inform left %d sessions and %v", h.Sessions(), rec.types())
	}
	if resp := post(h, informBody("ABC123"), ""); !strings.Contains(resp.Body.String(), "InformResponse") {
		t.Errorf("accepted Inform: %s", resp.Body)
	}
}

func TestDoID(t *testing.T) {
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		_, err := s.DoID(ctx, "herder-17", &rpc.RebootRequest{})
		return err
	})
	h := newHandler(t, Config[struct{}]{Driver: driver})
	id := openSession(t, h)
	rec := post(h, "", id)
	if !strings.Contains(rec.Body.String(), `>herder-17</cwmp:ID>`) {
		t.Errorf("%s", rec.Body)
	}
}

type countingMetrics struct {
	NopMetrics
	mu                        sync.Mutex
	admitted, answers, faults int
	transfers, transferFaults int
}

func (m *countingMetrics) InformAdmitted() { m.mu.Lock(); m.admitted++; m.mu.Unlock() }
func (m *countingMetrics) RPCAnswered(_ string, fault bool) {
	m.mu.Lock()
	m.answers++
	if fault {
		m.faults++
	}
	m.mu.Unlock()
}
func (m *countingMetrics) TransferReported(fault bool) {
	m.mu.Lock()
	m.transfers++
	if fault {
		m.transferFaults++
	}
	m.mu.Unlock()
}

func TestMetricsAndRejectedRequests(t *testing.T) {
	m := &countingMetrics{}
	rec := &recorder{}
	driver := DriverFunc[struct{}](func(ctx context.Context, s *Session[struct{}]) error {
		s.Do(ctx, &rpc.RebootRequest{})
		return nil
	})
	h := newHandler(t, Config[struct{}]{Driver: driver, Metrics: m, Sink: rec})
	id := openSession(t, h)
	post(h, envelope("2", `<cwmp:TransferComplete><CommandKey>k</CommandKey><FaultStruct><FaultCode>9010</FaultCode><FaultString>failed</FaultString></FaultStruct><StartTime>2026-12-19T12:00:00Z</StartTime><CompleteTime>2026-12-19T12:00:00Z</CompleteTime></cwmp:TransferComplete>`), id)
	body := post(h, "", id).Body.String()
	cwmpIDOf, _ := cwmpID(t, body)
	post(h, envelope(cwmpIDOf, `<soap:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault><FaultCode>9001</FaultCode><FaultString>denied</FaultString></cwmp:Fault></detail></soap:Fault>`), id)
	post(h, "<not soap", "")

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.admitted != 1 || m.answers != 1 || m.faults != 1 || m.transfers != 1 || m.transferFaults != 1 {
		t.Errorf("metrics = %+v", m)
	}
	found := false
	for _, e := range rec.events {
		if r, ok := e.(RequestRejected); ok && r.Stage == "envelope" {
			found = true
		}
	}
	if !found {
		t.Errorf("no rejected-request event: %v", rec.types())
	}
}
