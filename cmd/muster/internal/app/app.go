// Package app assembles the binary: the store, the command queue, the
// CWMP engine with the queue's driver, the USP controller, the bulk
// data collector, the event bus and the API, and the sinks that join
// them. Listeners and the
// config file are main's.
package app

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ispx-limited/muster/cmd/muster/internal/api"
	"github.com/ispx-limited/muster/cmd/muster/internal/commands"
	"github.com/ispx-limited/muster/cmd/muster/internal/events"
	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/cwmp"
	"github.com/ispx-limited/muster/usp"
)

// Config is what the binary runs with. Store is required.
type Config struct {
	Instance string
	Version  string
	Logger   *slog.Logger

	Store  *store.Store
	Tokens []api.Token

	// CWMP: Auth nil admits every CPE. Driver and Sink are set here.
	CWMP     cwmp.Config[string]
	Commands commands.Config
	// ConnectionRequestTimeout bounds each connection request.
	ConnectionRequestTimeout time.Duration

	// USP: EndpointID is required. Sink is set here.
	USP usp.Config[string]

	// BulkData is the HTTP bulk data collector.
	BulkData BulkDataConfig

	// MaxWait caps how long an API call waits for a device.
	MaxWait time.Duration
	// OutboundAllow lists prefixes connection requests may reach despite
	// the address rules.
	OutboundAllow []string
}

// App is the assembled binary.
type App struct {
	Bus   *events.Bus
	Store *store.Store
	Queue *commands.Queue
	CWMP  *cwmp.Handler[string]
	USP   *usp.Controller[string]
	API   http.Handler
	// BulkData is the HTTP bulk data collector, served on its own
	// listeners.
	BulkData http.Handler
}

// New assembles the binary.
func New(cfg Config) (*App, error) {
	if cfg.Store == nil {
		return nil, errors.New("app: no store")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	bus := events.NewBus("muster/"+cfg.Instance, cfg.Logger)

	qcfg := cfg.Commands
	qcfg.Emit = func(e commands.Event) { events.Commands(bus, e) }
	if cfg.CWMP.HoldTimeout > 0 && (qcfg.MaxHold <= 0 || qcfg.MaxHold >= cfg.CWMP.HoldTimeout) {
		// A hold that outlasts the engine's would end the session.
		qcfg.MaxHold = cfg.CWMP.HoldTimeout * 5 / 6
	}
	queue := commands.New(qcfg)

	ccfg := cfg.CWMP
	ccfg.Driver = commands.Driver[string]{Queue: queue}
	ccfg.Sink = cwmpSink{bus: bus, store: cfg.Store}
	ccfg.Logger = cfg.Logger
	handler, err := cwmp.New(ccfg)
	if err != nil {
		queue.Close()
		return nil, err
	}

	ucfg := cfg.USP
	ucfg.Sink = uspSink{bus: bus, store: cfg.Store}
	ucfg.Logger = cfg.Logger
	controller, err := usp.New(ucfg)
	if err != nil {
		queue.Close()
		return nil, err
	}

	requester, err := cwmp.NewConnectionRequester(cfg.ConnectionRequestTimeout, cfg.OutboundAllow...)
	if err != nil {
		queue.Close()
		return nil, err
	}
	a := &App{Bus: bus, Store: cfg.Store, Queue: queue, CWMP: handler, USP: controller,
		BulkData: newBulkData(cfg.BulkData, cfg.Store, bus, cfg.Logger)}
	a.API = api.New(api.Config[string, string]{
		Version:   cfg.Version,
		Tokens:    cfg.Tokens,
		Store:     cfg.Store,
		Queue:     queue,
		Sessions:  handler,
		Requester: requester,
		USP:       controller,
		Bus:       bus,
		Logger:    cfg.Logger,
		MaxWait:   cfg.MaxWait,
	})
	return a, nil
}

// Close ends sessions and agent connections, stops the queue, and
// closes the outputs. The store is the caller's.
func (a *App) Close() {
	a.CWMP.Shutdown()
	a.USP.Close()
	a.Queue.Close()
	a.Bus.Close()
}

// connectionRequestURLSuffix finds the connection request URL among the
// Inform's parameters. TR-069 makes ConnectionRequestURL a forced Inform
// parameter of the ManagementServer object under whichever root data
// model the CPE uses, so it is matched by its place, not by a root.
const connectionRequestURLSuffix = ".ManagementServer.ConnectionRequestURL"

type cwmpSink struct {
	bus   *events.Bus
	store *store.Store
}

func (k cwmpSink) Emit(s *cwmp.Session[string], e cwmp.Event) {
	events.CWMP(k.bus, s, e)
	if _, ok := e.(cwmp.SessionStarted); !ok || s == nil {
		return
	}
	in := s.Inform()
	codes := make([]string, len(in.Events))
	for i, ev := range in.Events {
		codes[i] = ev.EventCode
	}
	d := store.CWMPDevice{
		ID: s.Device().ID(), OUI: in.DeviceID.OUI, ProductClass: in.DeviceID.ProductClass,
		SerialNumber: in.DeviceID.SerialNumber, Manufacturer: in.DeviceID.Manufacturer,
		LastInform: s.Started().UTC(), LastEventCodes: codes, SourceAddress: s.SourceAddress(),
	}
	for _, p := range in.ParameterList {
		if strings.HasSuffix(p.Name, connectionRequestURLSuffix) {
			d.ConnectionRequestURL = p.Value
		}
	}
	k.store.SawCWMP(d)
}

type uspSink struct {
	bus   *events.Bus
	store *store.Store
}

func (k uspSink) Emit(a *usp.Agent[string], e usp.Event) {
	events.USP(k.bus, a, e)
	if _, ok := e.(usp.AgentConnected); ok {
		k.store.SawUSP(store.USPAgent{EndpointID: a.EndpointID, LastSeen: a.Connected.UTC(), SourceAddress: a.SourceAddress, Transport: a.Transport})
	}
}
