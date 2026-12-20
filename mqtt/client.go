// Package mqtt is an MQTT 3.1.1 client: what a USP controller needs of
// a broker, and nothing more. It connects over TCP, TLS or WebSocket,
// subscribes, publishes at QoS 0 or 1, keeps the connection alive and
// reconnects on its own.
//
// Sessions are clean: on every connection the client subscribes again,
// and a QoS 1 publish the broker has not acknowledged when the
// connection drops fails with ErrNotConnected rather than being sent
// again. A USP request has its own timeout and its own retry, which is
// the sender's to decide.
//
// Messages are handed to OnMessage on the connection's read goroutine,
// in the order the broker sent them, and a QoS 1 message is
// acknowledged once OnMessage returns.
package mqtt

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Options are one client's broker and behaviour.
type Options struct {
	// URL is the broker: mqtt://host:1883, mqtts://host:8883,
	// ws://host/path or wss://host/path.
	URL      string
	ClientID string
	Username string
	Password string
	// TLS is used for mqtts and wss. Nil trusts the system's roots.
	TLS *tls.Config
	// KeepAlive is the interval the broker is told; zero means 30s.
	KeepAlive time.Duration
	// Subscriptions are made on every connection.
	Subscriptions []Subscription
	// OnMessage receives each message. It runs on the read goroutine, so
	// a slow OnMessage holds up the ones behind it.
	OnMessage func(topic string, payload []byte)
	// OnConnect runs after each connection is made and subscribed.
	OnConnect func()
	// OnConnectionLost runs when a connection drops, before reconnecting.
	OnConnectionLost func(err error)
	// MaxPacket is the largest packet accepted; zero means 16 MiB.
	MaxPacket int
	Logger    *slog.Logger
}

// Subscription is one topic filter and the QoS asked for it.
type Subscription struct {
	Filter string
	QoS    byte
}

var (
	// ErrNotConnected is a publish while the broker is away, or one the
	// broker did not acknowledge before the connection dropped.
	ErrNotConnected = errors.New("mqtt: not connected")
	// ErrClosed is any call after Close.
	ErrClosed = errors.New("mqtt: client closed")
)

const (
	dialTimeout  = 15 * time.Second
	writeTimeout = 10 * time.Second
	maxBackoff   = 30 * time.Second
)

// Client is one connection to a broker, made again when it drops.
type Client struct {
	o Options

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu   sync.Mutex
	sess *session
}

// Dial connects, subscribes and returns once both succeeded; after
// that the client reconnects by itself until Close.
func Dial(ctx context.Context, o Options) (*Client, error) {
	if o.ClientID == "" {
		return nil, errors.New("mqtt: a client identifier is required")
	}
	if o.KeepAlive == 0 {
		o.KeepAlive = 30 * time.Second
	}
	if o.KeepAlive < time.Second || o.KeepAlive > 65535*time.Second {
		return nil, fmt.Errorf("mqtt: keepalive %s is out of range", o.KeepAlive)
	}
	if o.MaxPacket == 0 {
		o.MaxPacket = 16 << 20
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	for _, s := range o.Subscriptions {
		if s.QoS > 1 {
			return nil, fmt.Errorf("mqtt: subscription %s asks QoS %d; this client takes 0 or 1", s.Filter, s.QoS)
		}
	}
	if _, err := url.Parse(o.URL); err != nil {
		return nil, fmt.Errorf("mqtt: url: %w", err)
	}
	c := &Client{o: o, done: make(chan struct{})}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	s, err := c.connect(ctx)
	if err != nil {
		c.cancel()
		return nil, err
	}
	go c.run(s)
	return c, nil
}

// Connected reports whether a connection is open now.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess != nil
}

// Publish sends one message. At QoS 1 it waits for the broker's
// acknowledgement. Called from OnMessage it would wait on the goroutine
// that reads that acknowledgement; use Send there.
func (c *Client) Publish(ctx context.Context, topic string, qos byte, payload []byte) error {
	s, id, ack, err := c.publish(topic, qos, payload)
	if err != nil || ack == nil {
		return err
	}
	defer s.release(id)
	select {
	case <-ack:
		return nil
	case <-s.done:
		return ErrNotConnected
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Send writes one message and returns without waiting for the broker's
// acknowledgement, so it is safe from OnMessage.
func (c *Client) Send(topic string, qos byte, payload []byte) error {
	_, _, _, err := c.publish(topic, qos, payload)
	return err
}

func (c *Client) publish(topic string, qos byte, payload []byte) (*session, uint16, chan struct{}, error) {
	if qos > 1 {
		return nil, 0, nil, fmt.Errorf("mqtt: publish at QoS %d; this client sends 0 or 1", qos)
	}
	if c.ctx.Err() != nil {
		return nil, 0, nil, ErrClosed
	}
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s == nil {
		return nil, 0, nil, ErrNotConnected
	}
	if qos == 0 {
		b, err := encodePublish(topic, 0, 0, payload)
		if err != nil {
			return nil, 0, nil, err
		}
		return s, 0, nil, s.write(b)
	}
	// An acknowledgement removes its own entry, so one never waited for
	// does not hold its identifier.
	id, ack := s.reserve()
	b, err := encodePublish(topic, 1, id, payload)
	if err == nil {
		err = s.write(b)
	}
	if err != nil {
		s.release(id)
		return nil, 0, nil, err
	}
	return s, id, ack, nil
}

// Close disconnects and stops reconnecting.
func (c *Client) Close() error {
	if c.ctx.Err() != nil {
		return ErrClosed
	}
	c.cancel()
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s != nil {
		_ = s.write(disconnect)
		s.end(ErrClosed)
	}
	<-c.done
	return nil
}

// run waits out each session and makes the next, backing off while the
// broker cannot be reached.
func (c *Client) run(s *session) {
	defer close(c.done)
	for {
		select {
		case <-s.done:
		case <-c.ctx.Done():
			s.end(ErrClosed)
			<-s.done
			return
		}
		c.mu.Lock()
		c.sess = nil
		c.mu.Unlock()
		if c.ctx.Err() != nil {
			return
		}
		c.o.Logger.Warn("mqtt: connection lost", "url", c.o.URL, "err", s.err)
		if c.o.OnConnectionLost != nil {
			c.o.OnConnectionLost(s.err)
		}
		backoff := time.Second
		for {
			select {
			case <-time.After(backoff):
			case <-c.ctx.Done():
				return
			}
			next, err := c.connect(c.ctx)
			if err == nil {
				s = next
				break
			}
			c.o.Logger.Warn("mqtt: reconnect failed", "url", c.o.URL, "err", err)
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

// connect opens a connection, logs in, starts reading and subscribes.
func (c *Client) connect(ctx context.Context) (*session, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	s := &session{c: c, conn: conn, r: bufio.NewReaderSize(conn, 32<<10),
		done: make(chan struct{}), inflight: make(map[uint16]chan struct{})}
	s.lastRecv.Store(time.Now().UnixNano())

	b, err := encodeConnect(connectFields{clientID: c.o.ClientID, username: c.o.Username,
		password: c.o.Password, keepAlive: uint16(c.o.KeepAlive / time.Second)})
	if err != nil {
		conn.Close()
		return nil, err
	}
	// The CONNACK read honours the deadline but not a cancel, so Close
	// during a reconnect would wait it out; closing the conn ends it.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetReadDeadline(deadline)
	if err := s.write(b); err != nil {
		conn.Close()
		return nil, fmt.Errorf("mqtt: connect: %w", err)
	}
	p, err := readPacket(s.r, c.o.MaxPacket)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("mqtt: connect: %w", err)
	}
	if err := decodeConnack(p); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})

	go s.read()
	go s.keepAlive(c.o.KeepAlive)

	if len(c.o.Subscriptions) > 0 {
		if err := s.subscribe(ctx, c.o.Subscriptions); err != nil {
			s.end(err)
			<-s.done
			return nil, err
		}
		for _, f := range c.o.Subscriptions {
			c.o.Logger.Info("mqtt: subscribed", "filter", f.Filter)
		}
	}
	c.mu.Lock()
	c.sess = s
	c.mu.Unlock()
	if c.o.OnConnect != nil {
		c.o.OnConnect()
	}
	return s, nil
}

func (c *Client) dial(ctx context.Context) (conn, error) {
	u, err := url.Parse(c.o.URL)
	if err != nil {
		return nil, fmt.Errorf("mqtt: url: %w", err)
	}
	tc := c.o.TLS
	if tc == nil {
		tc = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if tc.ServerName == "" {
		tc = tc.Clone()
		tc.ServerName = u.Hostname()
	}
	switch u.Scheme {
	case "mqtt", "tcp":
		var d net.Dialer
		return d.DialContext(ctx, "tcp", hostPort(u, "1883"))
	case "mqtts", "ssl", "tls":
		d := tls.Dialer{Config: tc}
		nc, err := d.DialContext(ctx, "tcp", hostPort(u, "8883"))
		if err != nil {
			return nil, err
		}
		return nc.(*tls.Conn), nil
	case "ws", "wss":
		d := websocket.Dialer{Subprotocols: []string{"mqtt"}, TLSClientConfig: tc,
			HandshakeTimeout: dialTimeout, Proxy: http.ProxyFromEnvironment}
		ws, _, err := d.DialContext(ctx, u.String(), nil)
		if err != nil {
			return nil, err
		}
		return &wsConn{ws: ws}, nil
	}
	return nil, fmt.Errorf("mqtt: url scheme %q is not mqtt, mqtts, ws or wss", u.Scheme)
}

func hostPort(u *url.URL, port string) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// conn is what a session reads and writes: a TCP or TLS connection, or
// a WebSocket carrying MQTT in binary messages.
type conn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

// session is one connection.
type session struct {
	c    *Client
	conn conn
	r    *bufio.Reader

	wmu sync.Mutex

	lastRecv atomic.Int64

	imu      sync.Mutex
	nextID   uint16
	inflight map[uint16]chan struct{}
	suback   map[uint16][]byte

	endOnce sync.Once
	done    chan struct{}
	err     error
}

func (s *session) write(b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := s.conn.Write(b); err != nil {
		s.end(err)
		return ErrNotConnected
	}
	return nil
}

func (s *session) end(err error) {
	s.endOnce.Do(func() {
		s.err = err
		s.conn.Close()
		close(s.done)
	})
}

// reserve takes a free packet identifier and the channel its
// acknowledgement closes.
func (s *session) reserve() (uint16, chan struct{}) {
	s.imu.Lock()
	defer s.imu.Unlock()
	for {
		s.nextID++
		if s.nextID == 0 {
			continue
		}
		if _, used := s.inflight[s.nextID]; !used {
			ch := make(chan struct{})
			s.inflight[s.nextID] = ch
			return s.nextID, ch
		}
	}
}

func (s *session) release(id uint16) {
	s.imu.Lock()
	delete(s.inflight, id)
	delete(s.suback, id)
	s.imu.Unlock()
}

func (s *session) acknowledge(id uint16, codes []byte) {
	s.imu.Lock()
	defer s.imu.Unlock()
	ch, ok := s.inflight[id]
	if !ok {
		return
	}
	if codes != nil {
		if s.suback == nil {
			s.suback = make(map[uint16][]byte)
		}
		s.suback[id] = codes
	}
	delete(s.inflight, id)
	close(ch)
}

func (s *session) subscribe(ctx context.Context, subs []Subscription) error {
	id, ack := s.reserve()
	defer s.release(id)
	b, err := encodeSubscribe(id, subs)
	if err != nil {
		return err
	}
	if err := s.write(b); err != nil {
		return fmt.Errorf("mqtt: subscribe: %w", s.err)
	}
	select {
	case <-ack:
	case <-s.done:
		return fmt.Errorf("mqtt: subscribe: %w", s.err)
	case <-ctx.Done():
		return fmt.Errorf("mqtt: subscribe: %w", ctx.Err())
	}
	s.imu.Lock()
	codes := s.suback[id]
	s.imu.Unlock()
	for i, code := range codes {
		if code == 0x80 && i < len(subs) {
			return fmt.Errorf("mqtt: the broker refused the subscription to %s", subs[i].Filter)
		}
	}
	return nil
}

func (s *session) read() {
	for {
		p, err := readPacket(s.r, s.c.o.MaxPacket)
		if err != nil {
			s.end(err)
			return
		}
		s.lastRecv.Store(time.Now().UnixNano())
		if err := s.handle(p); err != nil {
			s.end(err)
			return
		}
	}
}

func (s *session) handle(p packet) error {
	switch p.kind {
	case typePublish:
		m, err := decodePublish(p)
		if err != nil {
			return err
		}
		if s.c.o.OnMessage != nil {
			s.c.o.OnMessage(m.topic, m.payload)
		}
		switch m.qos {
		case 1:
			return s.write(encodeAck(typePuback, m.id))
		case 2:
			return s.write(encodeAck(typePubrec, m.id))
		}
	case typePuback:
		id, err := decodeID(p)
		if err != nil {
			return err
		}
		s.acknowledge(id, nil)
	case typeSuback:
		id, err := decodeID(p)
		if err != nil {
			return err
		}
		s.acknowledge(id, p.body[2:])
	case typePubrel:
		id, err := decodeID(p)
		if err != nil {
			return err
		}
		return s.write(encodeAck(typePubcomp, id))
	case typePingresp, typeUnsuback, typePubrec, typePubcomp:
	default:
		return fmt.Errorf("mqtt: unexpected packet type %d from the broker", p.kind)
	}
	return nil
}

// keepAlive pings at half the interval and gives up on a broker that
// has sent nothing for one and a half.
func (s *session) keepAlive(every time.Duration) {
	t := time.NewTicker(every / 2)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			if time.Since(time.Unix(0, s.lastRecv.Load())) > every*3/2 {
				s.end(errors.New("mqtt: the broker stopped answering"))
				return
			}
			_ = s.write(pingreq)
		}
	}
}

// wsConn carries MQTT over a WebSocket: each write is one binary
// message, and reads run across message boundaries, which MQTT over
// WebSocket allows.
type wsConn struct {
	ws *websocket.Conn
	r  io.Reader
}

func (w *wsConn) Read(p []byte) (int, error) {
	for {
		if w.r == nil {
			kind, r, err := w.ws.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				continue
			}
			w.r = r
		}
		n, err := w.r.Read(p)
		if err == io.EOF {
			w.r = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (w *wsConn) Write(p []byte) (int, error) {
	if err := w.ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *wsConn) Close() error                       { return w.ws.Close() }
func (w *wsConn) SetReadDeadline(t time.Time) error  { return w.ws.SetReadDeadline(t) }
func (w *wsConn) SetWriteDeadline(t time.Time) error { return w.ws.SetWriteDeadline(t) }
