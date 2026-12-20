package app

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ispx-limited/muster/cmd/muster/internal/api"
	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/cwmp/soap"
	"github.com/ispx-limited/muster/usp"
	"github.com/ispx-limited/muster/usp/codec"
	uspmsg "github.com/ispx-limited/muster/usp/codec/usp"
)

const (
	readToken    = "read-token"
	commandToken = "command-token"
	adminToken   = "admin-token"
	deviceID     = "00259E-Router-ABC123"
	agentID      = "os::00259E-ABC123"
	ns           = "urn:dslforum-org:cwmp-1-2"
)

type rig struct {
	t    *testing.T
	app  *App
	api  string
	acs  string
	usp  string
	stop func()
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st, err := store.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{
		Instance: "test",
		Version:  "0.0.0-test",
		Store:    st,
		Tokens: []api.Token{
			{Name: "reader", Value: readToken, Scopes: []api.Scope{api.ScopeRead}},
			{Name: "provisioning", Value: commandToken, Scopes: []api.Scope{api.ScopeRead, api.ScopeCommand}},
			{Name: "operator", Value: adminToken, Scopes: []api.Scope{api.ScopeRead, api.ScopeCommand, api.ScopeAdmin}},
		},
		CWMP: cwmp.Config[string]{HoldTimeout: 5 * time.Second},
		USP:  usp.Config[string]{EndpointID: "self::muster"},
		// The simulated CPE listens on loopback, which the address rules
		// refuse.
		OutboundAllow: []string{"127.0.0.0/8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	apiSrv := httptest.NewServer(a.API)
	acsSrv := httptest.NewServer(a.CWMP)
	uspSrv := httptest.NewServer(a.USP.WebSocketHandler())
	r := &rig{t: t, app: a, api: apiSrv.URL, acs: acsSrv.URL, usp: uspSrv.URL}
	t.Cleanup(func() {
		a.Close()
		apiSrv.Close()
		acsSrv.Close()
		uspSrv.Close()
		st.Close()
	})
	return r
}

func (r *rig) call(method, path, token string, body any) (int, map[string]any) {
	r.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, r.api+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// cpe is a CPE: it informs when told to, and when muster's connection
// request arrives.
type cpe struct {
	t       *testing.T
	acs     string
	crURL   string
	wake    chan struct{}
	answers map[string]string
	done    chan struct{}
}

func newCPE(t *testing.T, acs string) *cpe {
	c := &cpe{t: t, acs: acs, wake: make(chan struct{}, 4), done: make(chan struct{}),
		answers: map[string]string{
			"GetParameterValues": `<cwmp:GetParameterValuesResponse><ParameterList><ParameterValueStruct><Name>Device.WiFi.Radio.1.Channel</Name><Value xsi:type="xsd:unsignedInt">36</Value></ParameterValueStruct></ParameterList></cwmp:GetParameterValuesResponse>`,
			"Reboot":             `<cwmp:RebootResponse></cwmp:RebootResponse>`,
		}}
	cr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.wake <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(cr.Close)
	c.crURL = cr.URL + "/cr"
	go func() {
		for {
			select {
			case <-c.wake:
				c.session("6 CONNECTION REQUEST")
			case <-c.done:
				return
			}
		}
	}()
	t.Cleanup(func() { close(c.done) })
	return c
}

func (c *cpe) session(code string) {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	body := c.post(client, `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="`+ns+`" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><soap:Header><cwmp:ID soap:mustUnderstand="1">1</cwmp:ID></soap:Header><soap:Body><cwmp:Inform>
<DeviceId><Manufacturer>ExampleCo</Manufacturer><OUI>00259E</OUI><ProductClass>Router</ProductClass><SerialNumber>ABC123</SerialNumber></DeviceId>
<Event><EventStruct><EventCode>`+code+`</EventCode><CommandKey></CommandKey></EventStruct></Event>
<MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-19T12:00:00Z</CurrentTime><RetryCount>0</RetryCount>
<ParameterList><ParameterValueStruct><Name>Device.ManagementServer.ConnectionRequestURL</Name><Value xsi:type="xsd:string">`+c.crURL+`</Value></ParameterValueStruct></ParameterList>
</cwmp:Inform></soap:Body></soap:Envelope>`)
	if body == nil {
		return
	}
	body = c.post(client, "")
	for body != nil {
		env, err := soap.Parse(body)
		if err != nil {
			c.t.Errorf("cpe: %v", err)
			return
		}
		answer := c.answers[env.Body.Method]
		body = c.post(client, `<?xml version="1.0"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="`+ns+`" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><soap:Header><cwmp:ID soap:mustUnderstand="1">`+env.Header.ID+`</cwmp:ID></soap:Header><soap:Body>`+answer+`</soap:Body></soap:Envelope>`)
	}
}

// post returns the body of a 200, or nil when the session is over.
func (c *cpe) post(client *http.Client, body string) []byte {
	resp, err := client.Post(c.acs, "text/xml", strings.NewReader(body))
	if err != nil {
		c.t.Errorf("cpe post: %v", err)
		return nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	return b
}

func TestTokensAndScopes(t *testing.T) {
	r := newRig(t)
	if code, body := r.call("GET", "/v1/health", "", nil); code != 200 || body["version"] != "0.0.0-test" {
		t.Errorf("health: %d %v", code, body)
	}
	if code, body := r.call("GET", "/v1/cwmp/devices", "", nil); code != 401 || body["request_id"] == nil {
		t.Errorf("no token: %d %v", code, body)
	}
	if code, _ := r.call("GET", "/v1/cwmp/devices", "nope", nil); code != 401 {
		t.Errorf("unknown token: %d", code)
	}
	if code, _ := r.call("GET", "/v1/cwmp/devices", readToken, nil); code != 200 {
		t.Errorf("read: %d", code)
	}
	if code, _ := r.call("DELETE", "/v1/cwmp/devices/"+deviceID, commandToken, nil); code != 403 {
		t.Errorf("command token forgetting a device: %d", code)
	}
	if code, _ := r.call("POST", "/v1/cwmp/devices/"+deviceID+"/commands", readToken, map[string]any{"rpcs": []any{map[string]any{"method": "Reboot"}}}); code != 403 {
		t.Errorf("read token sending a command: %d", code)
	}
}

func TestCommandWakesTheDeviceAndReturnsItsAnswer(t *testing.T) {
	r := newRig(t)
	stream := r.subscribe("muster.cwmp.rpc.completed")
	c := newCPE(t, r.acs)

	c.session("1 BOOT")
	r.app.Store.Flush()
	code, dev := r.call("GET", "/v1/cwmp/devices/"+deviceID, readToken, nil)
	if code != 200 || dev["connection_request_url"] != c.crURL || dev["in_session"] != false {
		t.Fatalf("device: %d %v", code, dev)
	}

	code, cmd := r.call("POST", "/v1/cwmp/devices/"+deviceID+"/commands", commandToken, map[string]any{
		"rpcs": []any{map[string]any{"method": "GetParameterValues", "params": map[string]any{
			"parameter_names": []string{"Device.WiFi.Radio.1.Channel"}}}},
		"connection_request": true,
		"wait":               "5s",
	})
	if code != 200 || cmd["status"] != "completed" {
		t.Fatalf("command: %d %v", code, cmd)
	}
	results := cmd["results"].([]any)
	resp := results[0].(map[string]any)["response"].(map[string]any)
	params := resp["parameters"].([]any)
	if params[0].(map[string]any)["value"] != "36" {
		t.Errorf("results = %v", results)
	}
	if cr := cmd["connection_request"].(map[string]any); cr["status"] != "accepted" {
		t.Errorf("connection request = %v", cr)
	}

	ev := stream.next(t)
	if ev.Type != "muster.cwmp.rpc.completed" || ev.Subject != deviceID {
		t.Errorf("event = %+v", ev)
	}

	code, got := r.call("GET", "/v1/cwmp/commands/"+cmd["id"].(string), readToken, nil)
	if code != 200 || got["status"] != "completed" {
		t.Errorf("command by ID: %d %v", code, got)
	}
}

func TestCommandWithoutWaitIsAccepted(t *testing.T) {
	r := newRig(t)
	c := newCPE(t, r.acs)
	c.session("1 BOOT")
	r.app.Store.Flush()

	code, cmd := r.call("POST", "/v1/cwmp/devices/"+deviceID+"/commands", commandToken, map[string]any{
		"rpcs": []any{map[string]any{"method": "Reboot"}},
	})
	if code != 202 || cmd["status"] != "queued" {
		t.Fatalf("command: %d %v", code, cmd)
	}
	id := cmd["id"].(string)
	if code, _ := r.call("DELETE", "/v1/cwmp/commands/"+id, commandToken, nil); code != 204 {
		t.Errorf("cancel: %d", code)
	}
	if code, _ := r.call("DELETE", "/v1/cwmp/commands/"+id, commandToken, nil); code != 409 {
		t.Errorf("cancel twice: %d", code)
	}
}

func TestCommandChecks(t *testing.T) {
	r := newRig(t)
	if code, _ := r.call("POST", "/v1/cwmp/devices/00259E-NOBODY/commands", commandToken, map[string]any{
		"rpcs": []any{map[string]any{"method": "Reboot"}}}); code != 404 {
		t.Errorf("unknown device: %d", code)
	}
	c := newCPE(t, r.acs)
	c.session("1 BOOT")
	r.app.Store.Flush()
	cases := []map[string]any{
		{"rpcs": []any{}},
		{"rpcs": []any{map[string]any{"method": "Reboot"}, map[string]any{"method": "Teleport"}}},
		{"rpcs": []any{map[string]any{"method": "SetParameterValues", "params": map[string]any{"parameters": []any{map[string]any{"name": "Device.X", "value": "1"}}}}}},
		{"rpcs": []any{map[string]any{"method": "Reboot"}}, "wait": "soon"},
		{"rpcs": []any{map[string]any{"method": "Reboot"}}, "surprise": true},
	}
	for _, body := range cases {
		code, p := r.call("POST", "/v1/cwmp/devices/"+deviceID+"/commands", commandToken, body)
		if code != 400 || p["detail"] == nil {
			t.Errorf("%v: %d %v", body, code, p)
		}
	}
	_, p := r.call("POST", "/v1/cwmp/devices/"+deviceID+"/commands", commandToken, cases[1])
	if !strings.HasPrefix(p["detail"].(string), "rpcs[1]") {
		t.Errorf("the bad RPC is not named: %v", p["detail"])
	}
}

func TestForgetAndCredential(t *testing.T) {
	r := newRig(t)
	stream := r.subscribe("muster.api.request")
	c := newCPE(t, r.acs)
	c.session("1 BOOT")
	r.app.Store.Flush()

	if code, _ := r.call("PUT", "/v1/cwmp/devices/"+deviceID+"/credential", adminToken, map[string]any{
		"username": "cpe", "password": "pw"}); code != 204 {
		t.Errorf("set credential: %d", code)
	}
	if ev := stream.next(t); !strings.Contains(string(ev.JSON), `"actor":"operator"`) || !strings.Contains(string(ev.JSON), `"action":"setCwmpCredential"`) {
		t.Errorf("audit event = %s", ev.JSON)
	}
	if code, _ := r.call("DELETE", "/v1/cwmp/devices/"+deviceID, adminToken, nil); code != 204 {
		t.Errorf("forget: %d", code)
	}
	if code, _ := r.call("GET", "/v1/cwmp/devices/"+deviceID, readToken, nil); code != 404 {
		t.Errorf("after forget: %d", code)
	}
}

type sse struct {
	ch chan sseEvent
}

type sseEvent struct {
	Type, Subject string
	JSON          []byte
}

func (r *rig) subscribe(types ...string) *sse {
	q := url.Values{"type": types}
	req, _ := http.NewRequest("GET", r.api+"/v1/events?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+readToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		r.t.Fatalf("stream: %v %v", err, resp)
	}
	s := &sse{ch: make(chan sseEvent, 16)}
	r.t.Cleanup(func() { resp.Body.Close() })
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		var cur sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				cur.Type = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				cur.JSON = []byte(line[len("data: "):])
				var env struct {
					Subject string `json:"subject"`
				}
				_ = json.Unmarshal(cur.JSON, &env)
				cur.Subject = env.Subject
			case line == "" && cur.Type != "":
				s.ch <- cur
				cur = sseEvent{}
			}
		}
	}()
	// The stream is live only: give it a moment to be registered.
	time.Sleep(50 * time.Millisecond)
	return s
}

func (s *sse) next(t *testing.T) sseEvent {
	t.Helper()
	select {
	case e := <-s.ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event on the stream")
		return sseEvent{}
	}
}

func TestUSPRequestThroughTheAPI(t *testing.T) {
	r := newRig(t)
	if code, _ := r.call("POST", "/v1/usp/agents/"+agentID+"/requests", commandToken, map[string]any{
		"request": map[string]any{"get": map[string]any{"param_paths": []string{"Device."}}}}); code != 409 {
		t.Errorf("not connected: %d", code)
	}

	u := "ws" + strings.TrimPrefix(r.usp, "http") + "/?eid=" + url.QueryEscape(agentID)
	h := http.Header{"Authorization": []string{"Basic " + base64.StdEncoding.EncodeToString([]byte(":x"))}}
	ws, _, err := (&websocket.Dialer{Subprotocols: []string{usp.Subprotocol}}).Dial(u, h)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	go func() {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		_, msg, _ := codec.Decode(data)
		reply, _ := codec.EncodeWrapped(&uspmsg.Msg{
			Header: &uspmsg.Header{MsgId: msg.GetHeader().GetMsgId(), MsgType: uspmsg.Header_GET_RESP},
			Body: &uspmsg.Body{MsgBody: &uspmsg.Body_Response{Response: &uspmsg.Response{RespType: &uspmsg.Response_GetResp{GetResp: &uspmsg.GetResp{
				ReqPathResults: []*uspmsg.GetResp_RequestedPathResult{{RequestedPath: "Device.WiFi.Radio.1.",
					ResolvedPathResults: []*uspmsg.GetResp_ResolvedPathResult{{ResolvedPath: "Device.WiFi.Radio.1.", ResultParams: map[string]string{"Channel": "36"}}}}},
			}}}}},
		}, agentID, "self::muster")
		ws.WriteMessage(websocket.BinaryMessage, reply)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := r.app.USP.Agent(agentID); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("agent never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}

	code, body := r.call("POST", "/v1/usp/agents/"+agentID+"/requests", commandToken, map[string]any{
		"request": map[string]any{"get": map[string]any{"param_paths": []string{"Device.WiFi.Radio.1."}}}, "wait": "3s"})
	if code != 200 {
		t.Fatalf("request: %d %v", code, body)
	}
	b, _ := json.Marshal(body)
	if !strings.Contains(string(b), `"get_resp"`) || !strings.Contains(string(b), `"Channel":"36"`) {
		t.Errorf("response = %s", b)
	}

	if code, _ := r.call("POST", "/v1/usp/agents/"+agentID+"/requests", commandToken, map[string]any{
		"request": map[string]any{"notify": map[string]any{"subscription_id": "x"}}}); code != 400 {
		t.Errorf("notify: %d", code)
	}
	r.app.Store.Flush()
	code, list := r.call("GET", "/v1/usp/agents", readToken, nil)
	agents, _ := list["agents"].([]any)
	if code != 200 || len(agents) != 1 || agents[0].(map[string]any)["connected"] != true {
		t.Errorf("agents: %d %v", code, list)
	}
}
