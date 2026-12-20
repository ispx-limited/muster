package mqtt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBroker accepts clients and plays the broker's side of each
// connection: it answers CONNECT, SUBSCRIBE and PINGREQ, acknowledges
// QoS 1 publishes, and hands every PUBLISH to the test.
type fakeBroker struct {
	t        *testing.T
	l        net.Listener
	refuse   byte // CONNACK return code
	denySub  bool
	noPuback bool

	mu        sync.Mutex
	conns     []net.Conn
	connects  []packet
	published chan message
	subscribe chan []string
}

func newBroker(t *testing.T) *fakeBroker {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBroker{t: t, l: l, published: make(chan message, 16), subscribe: make(chan []string, 4)}
	go b.accept()
	t.Cleanup(func() { l.Close(); b.dropAll() })
	return b
}

func (b *fakeBroker) url() string { return "mqtt://" + b.l.Addr().String() }

func (b *fakeBroker) accept() {
	for {
		c, err := b.l.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		b.conns = append(b.conns, c)
		b.mu.Unlock()
		go b.serve(c)
	}
}

func (b *fakeBroker) dropAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.Close()
	}
	b.conns = nil
}

func (b *fakeBroker) serve(c net.Conn) {
	r := bufio.NewReader(c)
	for {
		p, err := readPacket(r, 1<<20)
		if err != nil {
			return
		}
		switch p.kind {
		case typeConnect:
			b.mu.Lock()
			b.connects = append(b.connects, p)
			b.mu.Unlock()
			c.Write([]byte{typeConnack << 4, 2, 0, b.refuse})
		case typeSubscribe:
			id, _ := decodeID(p)
			var filters []string
			codes := []byte{}
			rest := p.body[2:]
			for len(rest) > 2 {
				n := int(rest[0])<<8 | int(rest[1])
				filters = append(filters, string(rest[2:2+n]))
				qos := rest[2+n]
				rest = rest[3+n:]
				if b.denySub {
					qos = 0x80
				}
				codes = append(codes, qos)
			}
			b.subscribe <- filters
			out := append([]byte{typeSuback << 4, byte(2 + len(codes)), byte(id >> 8), byte(id)}, codes...)
			c.Write(out)
		case typePublish:
			m, err := decodePublish(p)
			if err != nil {
				b.t.Errorf("broker: %v", err)
				return
			}
			b.published <- m
			if m.qos == 1 && !b.noPuback {
				c.Write(encodeAck(typePuback, m.id))
			}
		case typePingreq:
			c.Write([]byte{typePingresp << 4, 0})
		case typeDisconnect:
			c.Close()
			return
		}
	}
}

// deliver sends the client a message on every open connection.
func (b *fakeBroker) deliver(topic string, qos byte, payload []byte) {
	pkt, _ := encodePublish(topic, qos, 7, payload)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.Write(pkt)
	}
}

func dial(t *testing.T, o Options) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestConnectSubscribePublishAndReceive(t *testing.T) {
	b := newBroker(t)
	got := make(chan message, 1)
	c := dial(t, Options{URL: b.url(), ClientID: "ctl-1", Username: "u", Password: "p",
		Subscriptions: []Subscription{{Filter: "usp/v1/controller/+/#", QoS: 1}},
		OnMessage:     func(topic string, payload []byte) { got <- message{topic: topic, payload: payload} }})

	if f := <-b.subscribe; len(f) != 1 || f[0] != "usp/v1/controller/+/#" {
		t.Fatalf("subscribed to %v", f)
	}
	b.mu.Lock()
	cp := b.connects[0]
	b.mu.Unlock()
	if !bytes.Contains(cp.body, []byte("ctl-1")) || cp.body[7]&0xc2 != 0xc2 {
		t.Errorf("CONNECT %x lacks the client id, credentials or clean session", cp.body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Publish(ctx, "usp/v1/agent/x", 1, []byte("rec")); err != nil {
		t.Fatal(err)
	}
	if m := <-b.published; m.topic != "usp/v1/agent/x" || string(m.payload) != "rec" || m.qos != 1 || m.id == 0 {
		t.Errorf("published %+v", m)
	}

	b.deliver("usp/v1/controller/os::A", 1, []byte("hello"))
	select {
	case m := <-got:
		if m.topic != "usp/v1/controller/os::A" || string(m.payload) != "hello" {
			t.Errorf("received %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing received")
	}
}

func TestRefusedConnectionAndSubscription(t *testing.T) {
	b := newBroker(t)
	b.refuse = 5
	_, err := Dial(context.Background(), Options{URL: b.url(), ClientID: "c"})
	if !errors.Is(err, connackError(5)) {
		t.Errorf("refused connect: %v", err)
	}

	b2 := newBroker(t)
	b2.denySub = true
	_, err = Dial(context.Background(), Options{URL: b2.url(), ClientID: "c", Subscriptions: []Subscription{{Filter: "a/#", QoS: 1}}})
	if err == nil || !strings.Contains(err.Error(), "refused the subscription to a/#") {
		t.Errorf("refused subscription: %v", err)
	}
}

func TestReconnectsAndSubscribesAgain(t *testing.T) {
	b := newBroker(t)
	lost := make(chan error, 1)
	connected := make(chan struct{}, 4)
	c := dial(t, Options{URL: b.url(), ClientID: "c", Subscriptions: []Subscription{{Filter: "a/#", QoS: 1}},
		OnConnect: func() { connected <- struct{}{} }, OnConnectionLost: func(err error) { lost <- err }})
	<-b.subscribe
	<-connected

	b.dropAll()
	select {
	case <-lost:
	case <-time.After(2 * time.Second):
		t.Fatal("loss not reported")
	}
	if err := c.Send("a/b", 0, nil); !errors.Is(err, ErrNotConnected) {
		t.Errorf("send while away: %v", err)
	}
	select {
	case f := <-b.subscribe:
		if f[0] != "a/#" {
			t.Errorf("resubscribed to %v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not reconnect")
	}
	<-connected
	if !c.Connected() {
		t.Error("not connected after reconnect")
	}
}

func TestUnacknowledgedPublishFailsWhenTheConnectionDrops(t *testing.T) {
	b := newBroker(t)
	b.noPuback = true
	c := dial(t, Options{URL: b.url(), ClientID: "c"})
	errc := make(chan error, 1)
	go func() { errc <- c.Publish(context.Background(), "a", 1, []byte("x")) }()
	<-b.published
	b.dropAll()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrNotConnected) {
			t.Errorf("publish: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publish still waiting")
	}
}

// A QoS 1 publish from OnMessage must not wait on the goroutine that
// reads its own acknowledgement.
func TestSendFromOnMessage(t *testing.T) {
	b := newBroker(t)
	var c *Client
	ready := make(chan struct{})
	c = dial(t, Options{URL: b.url(), ClientID: "c", Subscriptions: []Subscription{{Filter: "in", QoS: 1}},
		OnMessage: func(string, []byte) { <-ready; c.Send("out", 1, []byte("ack")) }})
	close(ready)
	<-b.subscribe
	b.deliver("in", 1, []byte("x"))
	select {
	case m := <-b.published:
		if m.topic != "out" {
			t.Errorf("published %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing sent from OnMessage")
	}
}

func TestPacketLimitAndLengths(t *testing.T) {
	for _, n := range []int{0, 127, 128, 16383, 16384, 2097151, 2097152, maxRemainingLen} {
		b := appendLength(nil, n)
		got, err := readLength(bufio.NewReader(bytes.NewReader(b)))
		if err != nil || got != n {
			t.Errorf("length %d: got %d %v", n, got, err)
		}
	}
	if _, err := readLength(bufio.NewReader(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff, 0x01}))); err == nil {
		t.Error("a five byte length was accepted")
	}
	pkt, _ := encodePublish("t", 0, 0, make([]byte, 100))
	if _, err := readPacket(bufio.NewReader(bytes.NewReader(pkt)), 50); err == nil {
		t.Error("a packet over the limit was accepted")
	}
}

func TestKeepAliveGivesUpOnASilentBroker(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		r := bufio.NewReader(c)
		readPacket(r, 1<<20)
		c.Write([]byte{typeConnack << 4, 2, 0, 0})
		// Then nothing: pings go unanswered.
		for {
			if _, err := readPacket(r, 1<<20); err != nil {
				return
			}
		}
	}()
	lost := make(chan error, 1)
	c := dial(t, Options{URL: "mqtt://" + l.Addr().String(), ClientID: "c", KeepAlive: time.Second,
		OnConnectionLost: func(err error) { lost <- err }})
	_ = c
	select {
	case err := <-lost:
		if err == nil || !strings.Contains(err.Error(), "stopped answering") {
			t.Errorf("lost with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a silent broker was not given up on")
	}
}
