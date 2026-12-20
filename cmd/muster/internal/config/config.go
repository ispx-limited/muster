// Package config reads the binary's YAML file, as docs/configuration.md
// describes it.
//
// A ${NAME} anywhere in the file is replaced by the environment
// variable NAME before the file is read, which is how secrets reach it.
// API token values are never in the file: each is the environment
// variable MUSTER_API_TOKEN_ and the token's name in upper case.
package config

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the whole file.
type Config struct {
	Instance string    `yaml:"instance"`
	Log      Log       `yaml:"log"`
	CWMP     CWMP      `yaml:"cwmp"`
	USP      USP       `yaml:"usp"`
	BulkData BulkData  `yaml:"bulkdata"`
	API      API       `yaml:"api"`
	Metrics  Metrics   `yaml:"metrics"`
	Store    StoreConf `yaml:"store"`
	Outputs  []Output  `yaml:"outputs"`
	Outbound Outbound  `yaml:"outbound"`
}

// Outbound bounds where connection requests and webhooks may go.
type Outbound struct {
	// Allow lists prefixes reachable despite the address rules, which
	// refuse loopback, link-local and multicast addresses.
	Allow []string `yaml:"allow"`
}

// Log sets the log level: debug, info, warn or error.
type Log struct {
	Level string `yaml:"level"`
}

// Listener is one address with its own transport settings.
type Listener struct {
	Address string `yaml:"address"`
	// Path is where the USP WebSocket is served. CWMP is served at /.
	Path           string   `yaml:"path"`
	TrustedProxies []string `yaml:"trusted_proxies"`
	ProxyProtocol  bool     `yaml:"proxy_protocol"`
	TLS            *TLS     `yaml:"tls"`
}

// TLS is a listener's TLS.
type TLS struct {
	CertFile     string `yaml:"cert_file"`
	KeyFile      string `yaml:"key_file"`
	MinVersion   string `yaml:"min_version"`
	ClientCAFile string `yaml:"client_ca_file"`
	// ClientAuth is none, request or require.
	ClientAuth string `yaml:"client_auth"`
}

// CWMP is the TR-069 side.
type CWMP struct {
	Listeners         []Listener        `yaml:"listeners"`
	Auth              CWMPAuth          `yaml:"auth"`
	Session           Session           `yaml:"session"`
	ConnectionRequest ConnectionRequest `yaml:"connection_request"`
	Commands          Commands          `yaml:"commands"`
}

// CWMPAuth is how a CPE is authenticated.
type CWMPAuth struct {
	// Methods is any of digest and basic. Empty admits every CPE.
	Methods   []string `yaml:"methods"`
	Realm     string   `yaml:"realm"`
	Algorithm string   `yaml:"algorithm"`
	// NonceKey signs Digest nonces. Instances behind one load balancer
	// share it. Empty is a random key per process.
	NonceKey string `yaml:"nonce_key"`
	// FailuresPerMinute is each device's failure budget. Default 10.
	FailuresPerMinute int `yaml:"failures_per_minute"`
}

// Session bounds sessions.
type Session struct {
	MaxConcurrentInforms int      `yaml:"max_concurrent_informs"`
	BootstrapReserve     int      `yaml:"bootstrap_reserve"`
	IdleHold             Duration `yaml:"idle_hold"`
	TTL                  Duration `yaml:"ttl"`
	HoldTimeout          Duration `yaml:"hold_timeout"`
	MaxBodySize          int64    `yaml:"max_body_size"`
}

// ConnectionRequest bounds connection requests.
type ConnectionRequest struct {
	Timeout Duration `yaml:"timeout"`
}

// Commands bounds the command queue.
type Commands struct {
	MaxQueued int      `yaml:"max_queued"`
	Retain    Duration `yaml:"retain"`
}

// USP is the TR-369 side.
type USP struct {
	ControllerEndpointID string    `yaml:"controller_endpoint_id"`
	Auth                 USPAuth   `yaml:"auth"`
	WebSocket            WebSocket `yaml:"websocket"`
	MQTT                 []MQTT    `yaml:"mqtt"`
}

// USPAuth is how an agent is authenticated.
type USPAuth struct {
	// Disabled admits every agent. Only for a closed network.
	Disabled bool `yaml:"disabled"`
}

// WebSocket is the USP WebSocket MTP.
type WebSocket struct {
	Listeners []Listener `yaml:"listeners"`
}

// MQTT is one MQTT broker muster connects to as a USP controller.
type MQTT struct {
	URL             string `yaml:"url"`
	ClientID        string `yaml:"client_id"`
	Username        string `yaml:"username"`
	Password        string `yaml:"password"`
	CAFile          string `yaml:"ca_file"`
	ControllerTopic string `yaml:"controller_topic"`
	AgentTopic      string `yaml:"agent_topic"`
	// ReplyTo appends the reply-to convention to the topic an agent is
	// sent on. Default true; off for agents that subscribe to their own
	// topic exactly.
	ReplyTo *bool `yaml:"reply_to"`
}

// TLSConfig is the broker's TLS: the system's roots, or CAFile's.
func (m MQTT) TLSConfig() (*tls.Config, error) {
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if m.CAFile == "" {
		return tc, nil
	}
	pem, err := os.ReadFile(m.CAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("ca_file %s holds no certificate", m.CAFile)
	}
	tc.RootCAs = pool
	return tc, nil
}

// BulkData is the HTTP collector for TR-157 bulk data reports.
type BulkData struct {
	Listeners []Listener `yaml:"listeners"`
	// Realm is offered on a Basic challenge. Default muster-bulkdata.
	Realm  string `yaml:"realm"`
	Mirror Mirror `yaml:"mirror"`
}

// Mirror forwards a copy of each accepted report.
type Mirror struct {
	URL   string `yaml:"url"`
	Token string `yaml:"token"`
	// Apps limits the mirror to reports posted to /bulkdata/<app> for
	// these apps. Empty mirrors every report.
	Apps       []string `yaml:"apps"`
	QueueBytes int      `yaml:"queue_bytes"`
}

// API is the HTTP API.
type API struct {
	Address string     `yaml:"address"`
	TLS     *TLS       `yaml:"tls"`
	Tokens  []APIToken `yaml:"tokens"`
	// MaxWait caps how long a call waits for a device. Default 60s.
	MaxWait Duration `yaml:"max_wait"`
}

// APIToken is a named token and its scopes. Its value is in the
// environment.
type APIToken struct {
	Name   string   `yaml:"name"`
	Scopes []string `yaml:"scopes"`
	Value  string   `yaml:"-"`
}

// Metrics serves Prometheus metrics on their own address, unauthenticated.
type Metrics struct {
	Address string `yaml:"address"`
}

// StoreConf is the store.
type StoreConf struct {
	Path string `yaml:"path"`
	// Key seals credentials: 32 bytes in hex or base64.
	Key string `yaml:"key"`
}

// Output is one event output.
type Output struct {
	Type    string   `yaml:"type"`
	Name    string   `yaml:"name"`
	URL     string   `yaml:"url"`
	Subject string   `yaml:"subject"`
	Secret  string   `yaml:"secret"`
	Types   []string `yaml:"types"`
	Buffer  int      `yaml:"buffer"`
}

// Duration reads "30s", "5m" and the like.
type Duration struct{ time.Duration }

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %q is not a duration such as 30s", n.Line, n.Value)
	}
	d.Duration = v
	return nil
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Load reads and checks the file at path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw, os.LookupEnv)
}

// Parse reads and checks a file's content, taking ${NAME} references and
// token values from lookup.
func Parse(raw []byte, lookup func(string) (string, bool)) (*Config, error) {
	var missing []string
	expanded := envRef.ReplaceAllFunc(raw, func(m []byte) []byte {
		name := string(envRef.FindSubmatch(m)[1])
		v, ok := lookup(name)
		if !ok {
			missing = append(missing, name)
		}
		return []byte(v)
	})
	if len(missing) > 0 {
		return nil, fmt.Errorf("config: environment variables not set: %s", strings.Join(missing, ", "))
	}

	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(expanded))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	c.defaults()
	for i := range c.API.Tokens {
		t := &c.API.Tokens[i]
		v, ok := lookup("MUSTER_API_TOKEN_" + strings.ToUpper(strings.ReplaceAll(t.Name, "-", "_")))
		if !ok || len(v) < 16 {
			return nil, fmt.Errorf("config: token %q needs MUSTER_API_TOKEN_%s, at least 16 characters", t.Name, strings.ToUpper(strings.ReplaceAll(t.Name, "-", "_")))
		}
		t.Value = v
	}
	return &c, c.check()
}

func (c *Config) defaults() {
	if c.Instance == "" {
		c.Instance, _ = os.Hostname()
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.CWMP.Auth.Realm == "" {
		c.CWMP.Auth.Realm = "muster"
	}
	if c.CWMP.Auth.FailuresPerMinute == 0 {
		c.CWMP.Auth.FailuresPerMinute = 10
	}
	if c.API.Address == "" {
		c.API.Address = "127.0.0.1:8080"
	}
	for i := range c.USP.WebSocket.Listeners {
		if c.USP.WebSocket.Listeners[i].Path == "" {
			c.USP.WebSocket.Listeners[i].Path = "/usp"
		}
	}
	for i := range c.USP.MQTT {
		m := &c.USP.MQTT[i]
		if m.ControllerTopic == "" {
			m.ControllerTopic = "usp/v1/controller"
		}
		if m.ReplyTo == nil {
			on := true
			m.ReplyTo = &on
		}
		if m.AgentTopic == "" {
			m.AgentTopic = "usp/v1/agent/{endpoint_id}"
		}
		if m.ClientID == "" {
			m.ClientID = "muster-" + c.Instance
		}
	}
	for i := range c.Outputs {
		if c.Outputs[i].Name == "" {
			c.Outputs[i].Name = fmt.Sprintf("%s-%d", c.Outputs[i].Type, i+1)
		}
	}
}

func (c *Config) check() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if len(c.CWMP.Listeners) == 0 && len(c.USP.WebSocket.Listeners) == 0 && len(c.USP.MQTT) == 0 && len(c.BulkData.Listeners) == 0 {
		add("nothing to listen on: set cwmp.listeners, usp.websocket.listeners, usp.mqtt or bulkdata.listeners")
	}
	for i, l := range c.BulkData.Listeners {
		checkListener(add, fmt.Sprintf("bulkdata.listeners[%d]", i), l)
	}
	if m := c.BulkData.Mirror; m.URL != "" {
		u, err := url.Parse(m.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			add("bulkdata.mirror.url must be an http or https URL without credentials (put a token in bulkdata.mirror.token)")
		}
	}
	for i, l := range c.CWMP.Listeners {
		checkListener(add, fmt.Sprintf("cwmp.listeners[%d]", i), l)
	}
	for i, l := range c.USP.WebSocket.Listeners {
		checkListener(add, fmt.Sprintf("usp.websocket.listeners[%d]", i), l)
	}
	if (len(c.USP.WebSocket.Listeners) > 0 || len(c.USP.MQTT) > 0) && c.USP.ControllerEndpointID == "" {
		add("usp.controller_endpoint_id is required to serve USP")
	}
	for i, m := range c.USP.MQTT {
		if m.URL == "" {
			add("usp.mqtt[%d].url is required", i)
		}
		if !strings.Contains(m.AgentTopic, "{endpoint_id}") {
			add("usp.mqtt[%d].agent_topic must contain {endpoint_id}", i)
		}
	}
	for _, m := range c.CWMP.Auth.Methods {
		if m != "digest" && m != "basic" {
			add("cwmp.auth.methods: %q is not digest or basic", m)
		}
	}
	if s := c.CWMP.Session; s.HoldTimeout.Duration > 0 && s.IdleHold.Duration >= s.HoldTimeout.Duration {
		add("cwmp.session.idle_hold must be shorter than hold_timeout")
	}
	seen := map[string]bool{}
	for _, t := range c.API.Tokens {
		if t.Name == "" || seen[t.Name] {
			add("api.tokens: names must be present and unique")
		}
		seen[t.Name] = true
		for _, s := range t.Scopes {
			if s != "read" && s != "command" && s != "admin" {
				add("api.tokens[%s]: %q is not read, command or admin", t.Name, s)
			}
		}
	}
	if len(c.API.Tokens) == 0 {
		add("api.tokens: at least one token is needed; every call but the health check needs one")
	}
	for _, a := range c.Outbound.Allow {
		if _, err := netip.ParsePrefix(strings.TrimSpace(a)); err != nil {
			add("outbound.allow: %q is not a prefix such as 10.0.0.0/8", a)
		}
	}
	if c.Store.Key != "" {
		if _, err := c.StoreKey(); err != nil {
			add("store.key: %v", err)
		}
	}
	for i, o := range c.Outputs {
		switch o.Type {
		case "nats", "webhook":
		default:
			add("outputs[%d].type: %q is not nats or webhook", i, o.Type)
		}
		if o.URL == "" {
			add("outputs[%d].url is required", i)
		}
	}
	return errors.Join(errs...)
}

func checkListener(add func(string, ...any), where string, l Listener) {
	if l.Address == "" {
		add("%s.address is required", where)
	}
	if l.ProxyProtocol && len(l.TrustedProxies) == 0 {
		add("%s: proxy_protocol needs trusted_proxies, or any client could claim any address", where)
	}
	if t := l.TLS; t != nil {
		if t.CertFile == "" || t.KeyFile == "" {
			add("%s.tls needs cert_file and key_file", where)
		}
		switch t.ClientAuth {
		case "", "none", "request", "require":
		default:
			add("%s.tls.client_auth: %q is not none, request or require", where, t.ClientAuth)
		}
		if t.ClientAuth == "require" && t.ClientCAFile == "" {
			add("%s.tls: client_auth require needs client_ca_file", where)
		}
		switch t.MinVersion {
		case "", "1.0", "1.1", "1.2", "1.3":
		default:
			add("%s.tls.min_version: %q is not 1.0, 1.1, 1.2 or 1.3", where, t.MinVersion)
		}
	}
}

// StoreKey decodes the store key, or returns nil when none is set.
func (c *Config) StoreKey() ([]byte, error) {
	k := strings.TrimSpace(c.Store.Key)
	if k == "" {
		return nil, nil
	}
	if b, err := hex.DecodeString(k); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(k); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, errors.New("must be 32 bytes in hex (64 characters) or base64")
}
