package usp

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ispx-limited/muster/usp/endpoint"
)

// Subprotocol is the WebSocket subprotocol for USP Records in protocol
// buffers (TR-369 R-WS.9).
const Subprotocol = "v1.usp"

// sendBuffer is how many Records may wait for an agent's socket.
const sendBuffer = 32

// The upgrader accepts any Origin: agents are devices, not browsers, and
// what admits one is its credential.
var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	Subprotocols:    []string{Subprotocol},
	CheckOrigin:     func(*http.Request) bool { return true },
}

// WebSocketHandler is the http.Handler agents open their WebSocket
// session to (TR-369 4.3). The agent names itself in the eid query
// parameter (R-WS.10b) and must offer the v1.usp subprotocol (R-WS.12a).
func (c *Controller[A]) WebSocketHandler() http.Handler {
	return http.HandlerFunc(c.serveWebSocket)
}

func (c *Controller[A]) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	if !hasSubprotocol(r, Subprotocol) {
		http.Error(w, "Sec-WebSocket-Protocol must include "+Subprotocol, http.StatusBadRequest)
		return
	}
	eid := r.URL.Query().Get("eid")
	if eid == "" {
		http.Error(w, "?eid= is required", http.StatusBadRequest)
		return
	}
	if err := endpoint.Validate(eid); err != nil {
		http.Error(w, "eid is not TR-369 §2.2 endpoint-id shaped", http.StatusBadRequest)
		return
	}
	source := c.proxies.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))

	var admission A
	if c.cfg.Auth != nil {
		var err error
		admission, err = c.cfg.Auth.AuthenticateAgent(r, eid)
		switch {
		case err == nil:
		case errors.Is(err, ErrNoCredentialPresented):
			w.Header().Set("WWW-Authenticate", `Basic realm="usp"`)
			http.Error(w, "Authorization: Basic required", http.StatusUnauthorized)
			return
		case errors.Is(err, ErrAgentUnavailable) && !c.cfg.QuietRefusals:
			c.cfg.Logger.Error("usp: agent authentication unavailable", "err", err)
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		default:
			if c.cfg.Sink != nil {
				c.cfg.Sink.Emit(nil, AuthFailed{EndpointID: eid, SourceAddress: source, Reason: err})
			}
			if !c.cfg.QuietRefusals {
				w.Header().Set("WWW-Authenticate", `Basic realm="usp"`)
			}
			http.Error(w, "authentication failed", http.StatusUnauthorized)
			return
		}
	}

	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade has already answered the client.
		return
	}
	wc := &wsConn{ws: ws, out: make(chan []byte, sendBuffer)}
	wc.link = c.Connect(Agent[A]{
		EndpointID:    eid,
		Transport:     "websocket",
		SourceAddress: source,
		Admission:     admission,
	}, wc.queue, func() {
		// Close and WriteControl may run alongside the write pump.
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(c.cfg.WriteWait))
		_ = ws.Close()
	})
	go writePump(wc, c.cfg)
	go readPump(wc, c.cfg)
}

// wsConn is one agent's WebSocket under its Link.
type wsConn struct {
	ws   *websocket.Conn
	out  chan []byte
	link interface {
		Receive([]byte)
		Close(string)
		Done() <-chan struct{}
	}
}

// queue hands a Record to the write pump without blocking.
func (wc *wsConn) queue(record []byte) error {
	select {
	case wc.out <- record:
		return nil
	default:
		return ErrBusy
	}
}

func readPump[A any](wc *wsConn, cfg Config[A]) {
	defer wc.link.Close("connection closed")
	wc.ws.SetReadLimit(cfg.MaxMessageBytes)
	_ = wc.ws.SetReadDeadline(time.Now().Add(cfg.ReadTimeout))
	wc.ws.SetPongHandler(func(string) error {
		return wc.ws.SetReadDeadline(time.Now().Add(cfg.ReadTimeout))
	})
	for {
		kind, data, err := wc.ws.ReadMessage()
		if err != nil {
			return
		}
		// USP Records travel in binary frames (TR-369 4.3).
		if kind != websocket.BinaryMessage {
			continue
		}
		wc.link.Receive(data)
	}
}

func writePump[A any](wc *wsConn, cfg Config[A]) {
	ping := time.NewTicker(cfg.PingPeriod)
	defer func() {
		ping.Stop()
		wc.link.Close("write failed")
	}()
	done := wc.link.Done()
	for {
		select {
		case record := <-wc.out:
			_ = wc.ws.SetWriteDeadline(time.Now().Add(cfg.WriteWait))
			if err := wc.ws.WriteMessage(websocket.BinaryMessage, record); err != nil {
				return
			}
		case <-ping.C:
			_ = wc.ws.SetWriteDeadline(time.Now().Add(cfg.WriteWait))
			if err := wc.ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-done:
			return
		}
	}
}

func hasSubprotocol(r *http.Request, want string) bool {
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			if strings.TrimSpace(p) == want {
				return true
			}
		}
	}
	return false
}
