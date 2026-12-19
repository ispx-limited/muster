package usp

import (
	"errors"
	"net/http"
	"strings"
	"sync"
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
	if err := endpoint.Validate(eid); err != nil {
		http.Error(w, "eid must be a TR-369 Endpoint ID", http.StatusBadRequest)
		return
	}
	source := c.proxies.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))

	var admission A
	if c.cfg.Auth != nil {
		var err error
		admission, err = c.cfg.Auth.AuthenticateAgent(r, eid)
		switch {
		case err == nil:
		case errors.Is(err, ErrAgentUnavailable):
			c.cfg.Logger.Error("usp: agent authentication unavailable", "err", err)
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		default:
			if c.cfg.Sink != nil {
				c.cfg.Sink.Emit(nil, AuthFailed{EndpointID: eid, SourceAddress: source, Reason: err})
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="usp"`)
			http.Error(w, "authentication failed", http.StatusUnauthorized)
			return
		}
	}

	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade has already answered the client.
		return
	}
	a := &conn[A]{
		c:      c,
		ws:     ws,
		out:    make(chan []byte, sendBuffer),
		closed: make(chan struct{}),
		agent: Agent[A]{
			EndpointID:    eid,
			Transport:     "websocket",
			SourceAddress: source,
			Connected:     time.Now(),
			Admission:     admission,
		},
	}
	c.register(a)
	go a.writePump()
	go a.readPump()
}

// conn is one agent's WebSocket.
type conn[A any] struct {
	c     *Controller[A]
	ws    *websocket.Conn
	agent Agent[A]

	out       chan []byte
	closed    chan struct{}
	closeOnce sync.Once
}

// send queues a Record for the agent without blocking.
func (a *conn[A]) send(record []byte) error {
	select {
	case <-a.closed:
		return ErrDisconnected
	default:
	}
	select {
	case a.out <- record:
		return nil
	case <-a.closed:
		return ErrDisconnected
	default:
		return ErrBusy
	}
}

func (a *conn[A]) readPump() {
	defer a.close("connection closed")
	cfg := a.c.cfg
	a.ws.SetReadLimit(cfg.MaxMessageBytes)
	_ = a.ws.SetReadDeadline(time.Now().Add(cfg.ReadTimeout))
	a.ws.SetPongHandler(func(string) error {
		return a.ws.SetReadDeadline(time.Now().Add(cfg.ReadTimeout))
	})
	for {
		kind, data, err := a.ws.ReadMessage()
		if err != nil {
			return
		}
		// USP Records travel in binary frames (TR-369 4.3).
		if kind != websocket.BinaryMessage {
			continue
		}
		a.c.receive(a, data)
	}
}

func (a *conn[A]) writePump() {
	cfg := a.c.cfg
	ping := time.NewTicker(cfg.PingPeriod)
	defer func() {
		ping.Stop()
		a.close("write failed")
	}()
	for {
		select {
		case record := <-a.out:
			_ = a.ws.SetWriteDeadline(time.Now().Add(cfg.WriteWait))
			if err := a.ws.WriteMessage(websocket.BinaryMessage, record); err != nil {
				return
			}
		case <-ping.C:
			_ = a.ws.SetWriteDeadline(time.Now().Add(cfg.WriteWait))
			if err := a.ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-a.closed:
			_ = a.ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(cfg.WriteWait))
			return
		}
	}
}

// close ends the connection once, reporting reason if it was the
// agent's current one.
func (a *conn[A]) close(reason string) {
	a.closeOnce.Do(func() {
		close(a.closed)
		_ = a.ws.Close()
		a.c.unregister(a, reason)
	})
}

// replaced closes a connection a newer one for the same agent has
// taken over. The agent never left, so no disconnect is reported.
func (a *conn[A]) replaced() {
	a.closeOnce.Do(func() {
		close(a.closed)
		_ = a.ws.Close()
	})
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
