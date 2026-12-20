package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/cwmp/rpc"
	"github.com/ispx-limited/muster/cwmp/soap"
)

const (
	ns       = "urn:dslforum-org:cwmp-1-2"
	deviceID = "00259E-Router-ABC123"
)

const informBody = `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="` + ns + `">
<soap:Header><cwmp:ID soap:mustUnderstand="1">1</cwmp:ID></soap:Header>
<soap:Body><cwmp:Inform>
<DeviceId><Manufacturer>ExampleCo</Manufacturer><OUI>00259E</OUI><ProductClass>Router</ProductClass><SerialNumber>ABC123</SerialNumber></DeviceId>
<Event><EventStruct><EventCode>6 CONNECTION REQUEST</EventCode><CommandKey></CommandKey></EventStruct></Event>
<MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-19T12:00:00Z</CurrentTime><RetryCount>0</RetryCount><ParameterList></ParameterList>
</cwmp:Inform></soap:Body></soap:Envelope>`

func envelope(id, inner string) string {
	return `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="` + ns + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><soap:Header><cwmp:ID soap:mustUnderstand="1">` + id + `</cwmp:ID></soap:Header><soap:Body>` + inner + `</soap:Body></soap:Envelope>`
}

type events struct {
	mu  sync.Mutex
	all []Event
}

func (e *events) emit(ev Event) { e.mu.Lock(); e.all = append(e.all, ev); e.mu.Unlock() }
func (e *events) types() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, ev := range e.all {
		out = append(out, ev.Type())
	}
	return out
}

// rig is an ACS running the queue's driver, and a CPE to talk to it.
type rig struct {
	t      *testing.T
	q      *Queue
	ev     *events
	url    string
	client *http.Client
}

func newRig(t *testing.T, cfg Config) *rig {
	ev := &events{}
	cfg.Emit = ev.emit
	q := New(cfg)
	h, err := cwmp.New(cwmp.Config[struct{}]{Driver: Driver[struct{}]{Queue: q}, HoldTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() { h.Shutdown(); srv.Close(); q.Close() })
	jar, _ := cookiejar.New(nil)
	return &rig{t: t, q: q, ev: ev, url: srv.URL, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (r *rig) post(body string) (int, *soap.Envelope) {
	r.t.Helper()
	resp, err := r.client.Post(r.url, "text/xml", strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	env, err := soap.Parse(b)
	if err != nil {
		r.t.Fatalf("parse: %v\n%s", err, b)
	}
	return resp.StatusCode, env
}

func rpcs(t *testing.T, js string) []RPC {
	var out []RPC
	if err := json.Unmarshal([]byte(js), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestQueuedCommandRunsInTheNextSession(t *testing.T) {
	r := newRig(t, Config{})
	cmd, err := r.q.Enqueue(deviceID, rpcs(t, `[
		{"method":"GetParameterValues","params":{"parameter_names":["Device.WiFi.Radio.1.Channel"]}},
		{"method":"SetParameterValues","params":{"parameters":[{"name":"Device.WiFi.Radio.1.Channel","value":"40","type":"xsd:unsignedInt"}],"parameter_key":"k1"}}
	]`), 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if r.q.Queued(deviceID) != 1 {
		t.Fatal("not queued")
	}

	r.post(informBody)
	_, env := r.post("")
	if env.Body.Method != "GetParameterValues" {
		t.Fatalf("first RPC = %s", env.Body.Method)
	}
	_, env = r.post(envelope(env.Header.ID, `<cwmp:GetParameterValuesResponse><ParameterList><ParameterValueStruct><Name>Device.WiFi.Radio.1.Channel</Name><Value xsi:type="xsd:unsignedInt">36</Value></ParameterValueStruct></ParameterList></cwmp:GetParameterValuesResponse>`))
	if env.Body.Method != "SetParameterValues" || !strings.Contains(string(env.Body.InnerXML), "k1") {
		t.Fatalf("second RPC = %s", env.Body.Method)
	}
	if code, _ := r.post(envelope(env.Header.ID, `<cwmp:SetParameterValuesResponse><Status>0</Status></cwmp:SetParameterValuesResponse>`)); code != http.StatusNoContent {
		t.Fatalf("end: %d", code)
	}

	got, _ := r.q.Wait(context.Background(), cmd.ID)
	if got.Status != Completed || got.SessionID == "" || got.FinishedAt == nil {
		t.Fatalf("command = %+v", got)
	}
	gpv := got.Results[0].Response.(*rpc.GetParameterValuesResponse)
	if gpv.Parameters[0].Value != "36" || got.Results[1].Response.(*rpc.SetParameterValuesResponse).Status != 0 {
		t.Errorf("results = %+v", got.Results)
	}
	if strings.Join(r.ev.types(), ",") != "muster.cwmp.rpc.completed,muster.cwmp.rpc.completed" {
		t.Errorf("events = %v", r.ev.types())
	}
	if r.q.Queued(deviceID) != 0 {
		t.Error("still queued")
	}
}

func TestFaultStopsTheCommand(t *testing.T) {
	r := newRig(t, Config{})
	cmd, _ := r.q.Enqueue(deviceID, rpcs(t, `[
		{"method":"SetParameterValues","params":{"parameters":[{"name":"Device.X","value":"1","type":"xsd:int"}]}},
		{"method":"Reboot"}
	]`), 0, time.Minute)
	r.post(informBody)
	_, env := r.post("")
	code, _ := r.post(envelope(env.Header.ID, `<soap:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault><FaultCode>9003</FaultCode><FaultString>Invalid arguments</FaultString><SetParameterValuesFault><ParameterName>Device.X</ParameterName><FaultCode>9007</FaultCode><FaultString>Invalid value</FaultString></SetParameterValuesFault></cwmp:Fault></detail></soap:Fault>`))
	if code != http.StatusNoContent {
		t.Fatalf("after the fault the session should end: %d", code)
	}
	got, _ := r.q.Wait(context.Background(), cmd.ID)
	if got.Status != Faulted || got.Results[0].Status != "fault" || got.Results[0].Fault.Code != 9003 ||
		got.Results[0].Fault.ParameterFaults[0].Code != 9007 || got.Results[1].Status != "not_sent" {
		t.Errorf("command = %+v", got)
	}
}

func TestHoldKeepsTheSessionForTheNextCommand(t *testing.T) {
	r := newRig(t, Config{})
	r.q.Enqueue(deviceID, rpcs(t, `[{"method":"GetRPCMethods"}]`), 2*time.Second, time.Minute)
	r.post(informBody)
	_, env := r.post("")

	// While the CPE answers, the caller decides and queues a follow-up.
	go func() {
		time.Sleep(100 * time.Millisecond)
		r.q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot","params":{"command_key":"after"}}]`), 0, time.Minute)
	}()
	_, env = r.post(envelope(env.Header.ID, `<cwmp:GetRPCMethodsResponse><MethodList><string>Reboot</string></MethodList></cwmp:GetRPCMethodsResponse>`))
	if env == nil || env.Body.Method != "Reboot" {
		t.Fatalf("the held session should carry the follow-up, got %+v", env)
	}
	if code, _ := r.post(envelope(env.Header.ID, `<cwmp:RebootResponse></cwmp:RebootResponse>`)); code != http.StatusNoContent {
		t.Fatalf("end: %d", code)
	}
}

func TestSessionLostMidCommand(t *testing.T) {
	r := newRig(t, Config{})
	cmd, _ := r.q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot"},{"method":"FactoryReset"}]`), 0, time.Minute)
	r.post(informBody)
	r.post("")
	// The CPE sends a new Inform instead of answering: the old session ends.
	r.client.Jar, _ = cookiejar.New(nil)
	r.post(informBody)
	got, _ := r.q.Wait(context.Background(), cmd.ID)
	if got.Status != Aborted || got.Results[0].Status != "unanswered" || got.Results[1].Status != "not_sent" {
		t.Errorf("command = %+v", got)
	}
	found := false
	for _, ty := range r.ev.types() {
		found = found || ty == "muster.cwmp.command.aborted"
	}
	if !found {
		t.Errorf("events = %v", r.ev.types())
	}
}

func TestEnqueueChecks(t *testing.T) {
	q := New(Config{MaxQueued: 1})
	defer q.Close()
	bad := []string{
		`[{"method":"Teleport"}]`,
		`[{"method":"GetParameterValues","params":{"parameter_names":["x"],"typo":1}}]`,
		`[{"method":"SetParameterValues","params":{"parameters":[{"name":"Device.X","value":"1"}]}}]`,
		`[{"method":"AddObject","params":{"object_name":"Device.WiFi.SSID"}}]`,
	}
	for _, js := range bad {
		var inv *InvalidError
		if _, err := q.Enqueue(deviceID, rpcs(t, js), 0, time.Minute); !errors.As(err, &inv) {
			t.Errorf("%s: err = %v", js, err)
		}
	}
	if _, err := q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot"}]`), 0, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot"}]`), 0, time.Minute); !errors.Is(err, ErrQueueFull) {
		t.Errorf("over the limit: %v", err)
	}
}

func TestCancelExpireRetain(t *testing.T) {
	ev := &events{}
	q := New(Config{Retain: time.Minute, Emit: ev.emit})
	defer q.Close()
	a, _ := q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot"}]`), 0, time.Minute)
	b, _ := q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot"}]`), 0, time.Second)

	if err := q.Cancel(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.Cancel(a.ID); !errors.Is(err, ErrStarted) {
		t.Errorf("cancel twice: %v", err)
	}
	if err := q.Cancel("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancel unknown: %v", err)
	}

	q.sweep(time.Now().Add(2 * time.Second))
	if got, _ := q.Get(b.ID); got.Status != Expired || got.Results[0].Status != "not_sent" {
		t.Errorf("b = %+v", got)
	}
	if strings.Join(ev.types(), ",") != "muster.cwmp.command.expired" {
		t.Errorf("events = %v", ev.types())
	}
	q.sweep(time.Now().Add(2 * time.Minute))
	if _, ok := q.Get(a.ID); ok {
		t.Error("finished command outlived Retain")
	}
}

func TestWaitReturnsWhenTheContextEnds(t *testing.T) {
	q := New(Config{})
	defer q.Close()
	c, _ := q.Enqueue(deviceID, rpcs(t, `[{"method":"Reboot"}]`), 0, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got, ok := q.Wait(ctx, c.ID)
	if !ok || got.Status != Queued {
		t.Errorf("got %+v", got)
	}
}

func TestAnswerTimeoutLetsASlowCPEAnswer(t *testing.T) {
	ev := &events{}
	q := New(Config{Emit: ev.emit})
	h, err := cwmp.New(cwmp.Config[struct{}]{Driver: Driver[struct{}]{Queue: q}, CPETimeout: 100 * time.Millisecond, HoldTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() { h.Shutdown(); srv.Close(); q.Close() })
	jar, _ := cookiejar.New(nil)
	r := &rig{t: t, q: q, ev: ev, url: srv.URL, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}

	cmd, _ := q.EnqueueWith(deviceID, rpcs(t, `[{"method":"GetParameterNames","params":{"parameter_path":"Device.","next_level":false}}]`), Options{ExpiresIn: time.Minute, AnswerTimeout: 3 * time.Second})
	r.post(informBody)
	_, env := r.post("")
	time.Sleep(500 * time.Millisecond)
	r.post(envelope(env.Header.ID, `<cwmp:GetParameterNamesResponse><ParameterList></ParameterList></cwmp:GetParameterNamesResponse>`))
	if got, _ := q.Wait(context.Background(), cmd.ID); got.Status != Completed {
		t.Errorf("command = %+v", got)
	}
}
