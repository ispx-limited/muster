package usp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/ispx-limited/muster/mqtt"
	"github.com/ispx-limited/muster/usp/endpoint"
)

// MQTTConfig is one broker the controller reaches agents through
// (TR-369 MQTT MTP, over MQTT 3.1.1).
type MQTTConfig struct {
	// Client is the broker connection. Its Subscriptions, OnMessage and
	// OnConnectionLost are the transport's own and are overwritten.
	Client mqtt.Options
	// ControllerTopic is the topic under which agents publish: each
	// agent's Controller.{i}.MTP.{i}.MQTT.Topic is this topic followed by
	// its own Endpoint ID.
	ControllerTopic string
	// AgentTopic is where an agent is sent to when it gave no reply-to,
	// with {endpoint_id} in it.
	AgentTopic string
	// ReplyTo appends "/reply-to=" and the controller's own topic to the
	// topic an agent is sent on (the MQTT 3.1.1 convention of R-MQTT.24).
	// Leave it off for agents that subscribe to their own topic exactly
	// and answer on the controller topic they are configured with.
	ReplyTo bool
}

const replyToLevel = "reply-to="

// MQTT is the controller's connection to one broker. Each agent heard
// from, or reached with Reach, is a Link.
//
// An MQTT client cannot see who published a message, so an agent's
// identity comes from the topic. That is sound only when the broker
// lets each agent publish under its own Endpoint ID alone: the broker's
// ACL is what authenticates agents here. A Record whose from_id is not
// that Endpoint ID is dropped by the controller.
type MQTT[A any] struct {
	cfg    MQTTConfig
	c      *Controller[A]
	prefix string
	client *mqtt.Client
	logger *slog.Logger

	mu    sync.Mutex
	links map[string]*mqttLink[A]
}

type mqttLink[A any] struct {
	link    *Link[A]
	replyTo string
}

// ServeMQTT connects to the broker and subscribes to the controller
// topic. It returns once both succeeded; the connection is made again
// when it drops, and every agent's Link closes while the broker is away.
func (c *Controller[A]) ServeMQTT(ctx context.Context, cfg MQTTConfig) (*MQTT[A], error) {
	topic := strings.TrimSuffix(cfg.ControllerTopic, "/")
	if topic == "" || strings.ContainsAny(topic, "+#") {
		return nil, fmt.Errorf("usp: mqtt: controller topic %q is empty or holds a wildcard", cfg.ControllerTopic)
	}
	if !strings.Contains(cfg.AgentTopic, "{endpoint_id}") {
		return nil, errors.New("usp: mqtt: the agent topic must hold {endpoint_id}")
	}
	t := &MQTT[A]{cfg: cfg, c: c, prefix: topic + "/", links: make(map[string]*mqttLink[A])}

	o := cfg.Client
	o.Subscriptions = []mqtt.Subscription{{Filter: topic + "/+/#", QoS: 1}}
	o.OnMessage = t.receive
	o.OnConnectionLost = func(error) { t.closeAll("broker connection lost") }
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	t.logger = o.Logger
	client, err := mqtt.Dial(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("usp: mqtt: %w", err)
	}
	t.client = client
	return t, nil
}

// Close disconnects from the broker.
func (t *MQTT[A]) Close() {
	t.closeAll("controller closed")
	_ = t.client.Close()
}

// Reach makes an agent's Link before it has sent anything, so the
// controller can send it a request: over MQTT an agent is reachable
// whenever it is subscribed, which nothing here can see.
func (t *MQTT[A]) Reach(endpointID string) (*Link[A], error) {
	if err := endpoint.Validate(endpointID); err != nil {
		return nil, err
	}
	if !t.client.Connected() {
		return nil, ErrNotConnected
	}
	return t.linkFor(endpointID, ""), nil
}

func (t *MQTT[A]) receive(topic string, payload []byte) {
	eid, replyTo, ok := t.parse(topic)
	if !ok {
		t.logger.Warn("usp: mqtt: message on a topic that names no endpoint", "topic", topic)
		return
	}
	t.linkFor(eid, replyTo).Receive(payload)
}

// parse reads the agent's Endpoint ID, and its reply-to topic if it
// gave one, from a topic under the controller topic.
func (t *MQTT[A]) parse(topic string) (eid, replyTo string, ok bool) {
	rest, found := strings.CutPrefix(topic, t.prefix)
	if !found {
		return "", "", false
	}
	eid, tail, _ := strings.Cut(rest, "/")
	if endpoint.Validate(eid) != nil {
		return "", "", false
	}
	// The reply-to topic's own "/" are written "%2F", so it is one level.
	if v, found := strings.CutPrefix(tail, replyToLevel); found {
		replyTo = strings.ReplaceAll(v, "%2F", "/")
	}
	return eid, replyTo, true
}

// linkFor returns the agent's Link, making one on first contact, and
// keeps its reply-to topic current.
func (t *MQTT[A]) linkFor(eid, replyTo string) *Link[A] {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ml, ok := t.links[eid]; ok {
		select {
		case <-ml.link.Done():
		default:
			if replyTo != "" {
				ml.replyTo = replyTo
			}
			return ml.link
		}
	}
	if replyTo == "" {
		replyTo = strings.ReplaceAll(t.cfg.AgentTopic, "{endpoint_id}", eid)
	}
	ml := &mqttLink[A]{replyTo: replyTo}
	own := strings.ReplaceAll(t.prefix+eid, "/", "%2F")
	send := func(record []byte) error {
		t.mu.Lock()
		topic := ml.replyTo
		t.mu.Unlock()
		if t.cfg.ReplyTo {
			topic += "/" + replyToLevel + own
		}
		// Send, not Publish: this runs on the read goroutine when the
		// controller answers a Notify, and a Link's send must not block.
		if err := t.client.Send(topic, 1, record); err != nil {
			if errors.Is(err, mqtt.ErrNotConnected) || errors.Is(err, mqtt.ErrClosed) {
				return ErrDisconnected
			}
			return err
		}
		return nil
	}
	ml.link = t.c.Connect(Agent[A]{EndpointID: eid, Transport: "mqtt"}, send, func() {
		t.mu.Lock()
		if t.links[eid] == ml {
			delete(t.links, eid)
		}
		t.mu.Unlock()
	})
	t.links[eid] = ml
	return ml.link
}

func (t *MQTT[A]) closeAll(reason string) {
	t.mu.Lock()
	links := make([]*Link[A], 0, len(t.links))
	for _, ml := range t.links {
		links = append(links, ml.link)
	}
	t.mu.Unlock()
	for _, l := range links {
		l.Close(reason)
	}
}
