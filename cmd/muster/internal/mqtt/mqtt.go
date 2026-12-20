// Package mqtt carries USP over MQTT: muster connects to the operator's
// broker as a USP controller (TR-369 4.4), and each agent heard from
// becomes a usp.Link.
//
// MQTT 3.1.1, so the reply-to convention of R-MQTT.24 carries topics:
// an agent publishes to the controller topic with "/reply-to=" and its
// own topic appended, each "/" written "%2F", and muster answers there,
// appending its own the same way.
//
// An MQTT client cannot see who published a message, so an agent's
// identity is the topic level after the controller topic:
// <controller_topic>/<endpoint ID>. That is sound only when the broker
// lets each agent publish under its own Endpoint ID alone; the broker's
// ACL is what authenticates agents here. A Record whose from_id is not
// that Endpoint ID is dropped by the controller.
package mqtt

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/ispx-limited/muster/usp"
	"github.com/ispx-limited/muster/usp/endpoint"
)

// Config is one broker.
type Config struct {
	URL             string
	ClientID        string
	Username        string
	Password        string
	CAFile          string
	ControllerTopic string
	// AgentTopic is where an agent is answered when it gave no reply-to,
	// with {endpoint_id} in it.
	AgentTopic string
}

const replyToMarker = "/reply-to="

// Transport is muster's connection to one broker.
type Transport[A any] struct {
	cfg    Config
	c      *usp.Controller[A]
	logger *slog.Logger
	client paho.Client

	mu    sync.Mutex
	links map[string]*agentLink[A]

	// subscribed is closed once the first subscription is acknowledged.
	subscribed chan struct{}
	subOnce    sync.Once
	subErr     chan error
}

type agentLink[A any] struct {
	link    *usp.Link[A]
	replyTo string
}

// Start connects to the broker and subscribes. It returns once the first
// connection succeeds or fails; after that the client reconnects on its
// own, and every agent's Link closes while the broker is away.
func Start[A any](cfg Config, c *usp.Controller[A], logger *slog.Logger) (*Transport[A], error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("mqtt: url: %w", err)
	}
	broker := u.Host
	scheme := "tcp"
	switch u.Scheme {
	case "mqtt", "tcp":
	case "mqtts", "ssl", "tls":
		scheme = "ssl"
	case "ws", "wss":
		scheme = u.Scheme
		broker = u.Host + u.Path
	default:
		return nil, fmt.Errorf("mqtt: url scheme %q is not mqtt, mqtts, ws or wss", u.Scheme)
	}
	t := &Transport[A]{cfg: cfg, c: c, logger: logger, links: make(map[string]*agentLink[A]),
		subscribed: make(chan struct{}), subErr: make(chan error, 1)}

	opts := paho.NewClientOptions().
		AddBroker(scheme + "://" + broker).
		SetClientID(cfg.ClientID).
		SetProtocolVersion(4).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetConnectRetry(false).
		SetKeepAlive(30 * time.Second).
		SetMaxReconnectInterval(30 * time.Second).
		SetOrderMatters(true).
		SetOnConnectHandler(t.subscribe).
		SetConnectionLostHandler(func(_ paho.Client, err error) {
			logger.Warn("mqtt: connection lost", "broker", u.Host, "err", err)
			t.closeAll("broker connection lost")
		})
	if cfg.Username != "" {
		opts.SetUsername(cfg.Username).SetPassword(cfg.Password)
	}
	if scheme == "ssl" || scheme == "wss" {
		tc := &tls.Config{MinVersion: tls.VersionTLS12}
		if cfg.CAFile != "" {
			pem, err := os.ReadFile(cfg.CAFile)
			if err != nil {
				return nil, err
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("mqtt: ca_file %s holds no certificate", cfg.CAFile)
			}
			tc.RootCAs = pool
		}
		opts.SetTLSConfig(tc)
	}

	t.client = paho.NewClient(opts)
	tok := t.client.Connect()
	if !tok.WaitTimeout(15 * time.Second) {
		return nil, errors.New("mqtt: connect timed out")
	}
	if err := tok.Error(); err != nil {
		return nil, fmt.Errorf("mqtt: connect: %w", err)
	}
	// Connected is not listening: the subscription is made on connect,
	// on paho's goroutine. Until the broker acknowledges it, what an
	// agent publishes reaches no one, so Start returns only after it.
	select {
	case <-t.subscribed:
		return t, nil
	case err := <-t.subErr:
		t.client.Disconnect(250)
		return nil, err
	case <-time.After(15 * time.Second):
		t.client.Disconnect(250)
		return nil, errors.New("mqtt: subscribe timed out")
	}
}

// Close disconnects from the broker.
func (t *Transport[A]) Close() {
	t.closeAll("controller closed")
	t.client.Disconnect(250)
}

// subscribe runs on every connection, so a reconnect subscribes again.
func (t *Transport[A]) subscribe(client paho.Client) {
	filter := strings.TrimSuffix(t.cfg.ControllerTopic, "/") + "/+/#"
	tok := client.Subscribe(filter, 1, t.receive)
	if !tok.WaitTimeout(15 * time.Second) {
		t.subFailed(fmt.Errorf("mqtt: subscribe to %s timed out", filter))
		return
	}
	if err := tok.Error(); err != nil {
		t.subFailed(fmt.Errorf("mqtt: subscribe to %s: %w", filter, err))
		return
	}
	// A refused filter comes back as a SUBACK with the failure code,
	// not as an error.
	if st, ok := tok.(*paho.SubscribeToken); ok {
		for _, code := range st.Result() {
			if code == 0x80 {
				t.subFailed(fmt.Errorf("mqtt: the broker refused the subscription to %s", filter))
				return
			}
		}
	}
	t.logger.Info("mqtt: subscribed", "filter", filter)
	t.subOnce.Do(func() { close(t.subscribed) })
}

func (t *Transport[A]) subFailed(err error) {
	t.logger.Error("mqtt: subscribe failed", "err", err)
	select {
	case t.subErr <- err:
	default:
	}
}

func (t *Transport[A]) receive(_ paho.Client, m paho.Message) {
	eid, replyTo, ok := t.parse(m.Topic())
	if !ok {
		t.logger.Warn("mqtt: message on a topic that names no endpoint", "topic", m.Topic())
		return
	}
	t.linkFor(eid, replyTo).Receive(m.Payload())
}

// parse reads the agent's Endpoint ID and its reply-to topic from a
// topic under the controller topic.
func (t *Transport[A]) parse(topic string) (eid, replyTo string, ok bool) {
	prefix := strings.TrimSuffix(t.cfg.ControllerTopic, "/") + "/"
	rest, found := strings.CutPrefix(topic, prefix)
	if !found {
		return "", "", false
	}
	eid, tail, _ := strings.Cut(rest, "/")
	if endpoint.Validate(eid) != nil {
		return "", "", false
	}
	// The reply-to topic's own "/" are written "%2F", so it is one level.
	if v, ok := strings.CutPrefix(tail, replyToMarker[1:]); ok {
		replyTo = strings.ReplaceAll(v, "%2F", "/")
	}
	return eid, replyTo, true
}

// linkFor returns the agent's Link, making one on first contact, and
// keeps its reply-to topic current.
func (t *Transport[A]) linkFor(eid, replyTo string) *usp.Link[A] {
	t.mu.Lock()
	defer t.mu.Unlock()
	if al, ok := t.links[eid]; ok {
		select {
		case <-al.link.Done():
		default:
			if replyTo != "" {
				al.replyTo = replyTo
			}
			return al.link
		}
	}
	if replyTo == "" {
		replyTo = strings.ReplaceAll(t.cfg.AgentTopic, "{endpoint_id}", eid)
	}
	al := &agentLink[A]{replyTo: replyTo}
	ownTopic := strings.TrimSuffix(t.cfg.ControllerTopic, "/") + "/" + eid
	send := func(record []byte) error {
		t.mu.Lock()
		topic := al.replyTo + replyToMarker + strings.ReplaceAll(ownTopic, "/", "%2F")
		t.mu.Unlock()
		if !t.client.IsConnectionOpen() {
			return usp.ErrDisconnected
		}
		tok := t.client.Publish(topic, 1, false, record)
		go func() {
			if tok.WaitTimeout(10*time.Second) && tok.Error() != nil {
				t.logger.Warn("mqtt: publish failed", "endpoint_id", eid, "err", tok.Error())
			}
		}()
		return nil
	}
	al.link = t.c.Connect(usp.Agent[A]{EndpointID: eid, Transport: "mqtt"}, send, func() {
		t.mu.Lock()
		if t.links[eid] == al {
			delete(t.links, eid)
		}
		t.mu.Unlock()
	})
	t.links[eid] = al
	return al.link
}

func (t *Transport[A]) closeAll(reason string) {
	t.mu.Lock()
	links := make([]*usp.Link[A], 0, len(t.links))
	for _, al := range t.links {
		links = append(links, al.link)
	}
	t.mu.Unlock()
	for _, l := range links {
		l.Close(reason)
	}
}
