// Command muster is a minimal ACS for TR-069 and TR-369: devices
// connect, the API sends them RPCs, and what they report streams out as
// events. See docs/configuration.md for the config file.
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ispx-limited/muster/bulkdata"
	"github.com/ispx-limited/muster/cmd/muster/internal/api"
	"github.com/ispx-limited/muster/cmd/muster/internal/app"
	"github.com/ispx-limited/muster/cmd/muster/internal/commands"
	"github.com/ispx-limited/muster/cmd/muster/internal/config"
	"github.com/ispx-limited/muster/cmd/muster/internal/events"
	"github.com/ispx-limited/muster/cmd/muster/internal/listen"
	"github.com/ispx-limited/muster/cmd/muster/internal/metrics"
	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/cwmp/auth"
	"github.com/ispx-limited/muster/mqtt"
	"github.com/ispx-limited/muster/usp"
)

// version is set at build time.
var version = "dev"

func main() {
	path := flag.String("config", "/etc/muster/muster.yaml", "the config file")
	check := flag.Bool("check", false, "read the config file, report what is wrong with it, and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *check {
		fmt.Println("config ok")
		return
	}
	logger := newLogger(cfg.Log.Level)
	if err := run(cfg, logger); err != nil {
		logger.Error("muster stopped", "err", err)
		os.Exit(1)
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: l}))
}

func run(cfg *config.Config, logger *slog.Logger) error {
	key, err := cfg.StoreKey()
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Store.Path, key)
	if err != nil {
		return err
	}
	defer st.Close()
	if cfg.Store.Path != "" && key == nil {
		logger.Warn("store has no key: credentials cannot be stored, so authenticated devices are refused")
	}

	cwmpMetrics := &metrics.CWMP{}
	ccfg := cwmp.Config[string]{
		Metrics:              cwmpMetrics,
		MaxBodySize:          cfg.CWMP.Session.MaxBodySize,
		MaxConcurrentInforms: cfg.CWMP.Session.MaxConcurrentInforms,
		BootstrapReserve:     cfg.CWMP.Session.BootstrapReserve,
		SessionTTL:           cfg.CWMP.Session.TTL.Duration,
		HoldTimeout:          cfg.CWMP.Session.HoldTimeout.Duration,
		CookieSecure:         allTLS(cfg.CWMP.Listeners),
	}
	if ccfg.HoldTimeout == 0 {
		ccfg.HoldTimeout = 30 * time.Second
	}
	var authenticator *auth.Authenticator[string]
	if len(cfg.CWMP.Auth.Methods) > 0 {
		nonceKey := []byte(cfg.CWMP.Auth.NonceKey)
		if len(nonceKey) == 0 {
			nonceKey = make([]byte, 32)
			_, _ = rand.Read(nonceKey)
		}
		nonces := auth.NewNonceService(nonceKey, 5*time.Minute)
		limiter := auth.NewRateLimiter(cfg.CWMP.Auth.FailuresPerMinute, 0, nil)
		authenticator, err = auth.New[string](auth.Config{
			Realm:     cfg.CWMP.Auth.Realm,
			Digest:    contains(cfg.CWMP.Auth.Methods, "digest"),
			Basic:     contains(cfg.CWMP.Auth.Methods, "basic"),
			Algorithm: cfg.CWMP.Auth.Algorithm,
		}, auth.StoreVerifier{Store: st}, nonces, limiter)
		if err != nil {
			return err
		}
		defer authenticator.Stop()
		ccfg.Auth = authenticator
	} else if len(cfg.CWMP.Listeners) > 0 {
		logger.Warn("cwmp.auth.methods is empty: every CPE is admitted")
	}

	ucfg := usp.Config[string]{EndpointID: cfg.USP.ControllerEndpointID}
	if ucfg.EndpointID == "" {
		// USP is not served; the controller still needs a valid ID.
		ucfg.EndpointID = "self::muster"
	}
	if !cfg.USP.Auth.Disabled {
		ucfg.Auth = app.AgentAuth{Store: st}
	} else if len(cfg.USP.WebSocket.Listeners) > 0 {
		logger.Warn("usp.auth.disabled: every agent is admitted")
	}

	tokens := make([]api.Token, len(cfg.API.Tokens))
	for i, t := range cfg.API.Tokens {
		scopes := make([]api.Scope, len(t.Scopes))
		for j, s := range t.Scopes {
			scopes[j] = api.Scope(s)
		}
		tokens[i] = api.Token{Name: t.Name, Value: t.Value, Scopes: scopes}
	}

	var mirror *bulkdata.Mirror
	if m := cfg.BulkData.Mirror; m.URL != "" {
		mirror = &bulkdata.Mirror{URL: m.URL, Token: m.Token, Apps: m.Apps, MaxQueueBytes: m.QueueBytes, Logger: logger}
	}

	a, err := app.New(app.Config{
		Instance: cfg.Instance,
		Version:  version,
		Logger:   logger,
		Store:    st,
		Tokens:   tokens,
		CWMP:     ccfg,
		Commands: commands.Config{
			MaxQueued: cfg.CWMP.Commands.MaxQueued,
			Retain:    cfg.CWMP.Commands.Retain.Duration,
			IdleHold:  cfg.CWMP.Session.IdleHold.Duration,
		},
		ConnectionRequestTimeout: cfg.CWMP.ConnectionRequest.Timeout.Duration,
		USP:                      ucfg,
		BulkData:                 app.BulkDataConfig{Realm: cfg.BulkData.Realm, Mirror: mirror},
		MaxWait:                  cfg.API.MaxWait.Duration,
		OutboundAllow:            cfg.Outbound.Allow,
	})
	if err != nil {
		return err
	}
	defer a.Close()

	for _, o := range cfg.Outputs {
		var out events.Output
		switch o.Type {
		case "nats":
			out, err = events.NewNATS(o.URL, o.Subject)
		case "webhook":
			out, err = events.NewWebhook(o.URL, o.Secret, cfg.Outbound.Allow...)
		}
		if err != nil {
			return fmt.Errorf("output %s: %w", o.Name, err)
		}
		a.Bus.AddOutput(o.Name, out, o.Types, o.Buffer)
	}

	for _, m := range cfg.USP.MQTT {
		tc, err := m.TLSConfig()
		if err != nil {
			return fmt.Errorf("usp mqtt %s: %w", m.URL, err)
		}
		t, err := a.USP.ServeMQTT(context.Background(), usp.MQTTConfig{
			Client: mqtt.Options{URL: m.URL, ClientID: m.ClientID, Username: m.Username, Password: m.Password,
				TLS: tc, Logger: logger},
			ControllerTopic: m.ControllerTopic, AgentTopic: m.AgentTopic, ReplyTo: *m.ReplyTo,
		})
		if err != nil {
			return fmt.Errorf("usp mqtt %s: %w", m.URL, err)
		}
		defer t.Close()
		logger.Info("connected", "what", "usp-mqtt", "broker", m.URL, "controller_topic", m.ControllerTopic)
	}

	// A held CWMP request waits for the driver for up to the hold
	// timeout, so the response may take that long to start.
	cwmpOpts := listen.Options{WriteTimeout: ccfg.HoldTimeout + 30*time.Second, IdleTimeout: 2 * time.Minute}
	var servers []*listen.Server
	open := func(l config.Listener, h http.Handler, opts listen.Options, what string) error {
		s, err := listen.Open(l, h, opts, logger)
		if err != nil {
			return fmt.Errorf("%s listener: %w", what, err)
		}
		servers = append(servers, s)
		logger.Info("listening", "what", what, "address", s.Listener.Addr().String(), "tls", l.TLS != nil, "proxy_protocol", l.ProxyProtocol)
		return nil
	}
	for _, l := range cfg.CWMP.Listeners {
		if err := open(l, a.CWMP, cwmpOpts, "cwmp"); err != nil {
			return err
		}
	}
	for _, l := range cfg.USP.WebSocket.Listeners {
		mux := http.NewServeMux()
		mux.Handle(l.Path, a.USP.WebSocketHandler())
		if err := open(l, mux, listen.Options{}, "usp-websocket"); err != nil {
			return err
		}
	}
	// A report is one small document. The timeouts are what stop a device
	// on a bad line, or anyone else, holding a connection open.
	bulkOpts := listen.Options{ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	for _, l := range cfg.BulkData.Listeners {
		if err := open(l, a.BulkData, bulkOpts, "bulkdata"); err != nil {
			return err
		}
	}
	if err := open(config.Listener{Address: cfg.API.Address, TLS: cfg.API.TLS}, a.API, listen.Options{IdleTimeout: 2 * time.Minute}, "api"); err != nil {
		return err
	}
	if cfg.Metrics.Address != "" {
		h := metrics.Handler(cwmpMetrics, metrics.Gauges{
			CWMPSessions: a.CWMP.Sessions,
			USPAgents:    func() int { return len(a.USP.Agents()) },
		}, a.Bus)
		mux := http.NewServeMux()
		mux.Handle("/metrics", h)
		if err := open(config.Listener{Address: cfg.Metrics.Address}, mux, listen.Options{WriteTimeout: 10 * time.Second}, "metrics"); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if mirror != nil {
		go mirror.Run(ctx)
		logger.Info("mirroring bulk data reports", "url", cfg.BulkData.Mirror.URL, "apps", cfg.BulkData.Mirror.Apps)
	}
	failed := make(chan error, len(servers))
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Serve(); err != nil {
				failed <- err
			}
		}()
	}
	logger.Info("muster started", "version", version, "instance", cfg.Instance)

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("shutting down")
	case runErr = <-failed:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Sessions in progress finish first, within half the budget, while
	// new ones are turned away; whatever is left is then ended, so held
	// CWMP requests are answered and the servers can finish.
	drain, cancelDrain := context.WithTimeout(context.Background(), 5*time.Second)
	a.CWMP.Drain(drain)
	cancelDrain()
	a.CWMP.Shutdown()
	a.USP.Close()
	for _, s := range servers {
		_ = s.HTTP.Shutdown(shutdown)
	}
	wg.Wait()
	return runErr
}

func allTLS(ls []config.Listener) bool {
	if len(ls) == 0 {
		return false
	}
	for _, l := range ls {
		if l.TLS == nil {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}
