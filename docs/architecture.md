# Architecture

muster terminates TR-069 (CWMP) and TR-369 (USP), lets a caller send
requests to the devices that connect, and reports what the devices say
as events. This page is the map: the components, what each one holds,
and where the two ways of using muster differ.

## Two ways to use it

**As a binary.** `muster` reads a config file, opens the listeners,
serves the HTTP API in [`api/openapi.yaml`](../api/openapi.yaml) and
writes events to the outputs the config names. This is the whole ACS for
someone who wants to drive devices from their own code.

**As a library.** A program that already has an API and state of its
own imports the protocol packages and calls them directly. It supplies
the stores and receives events as Go values. The HTTP API, the config
file and the outputs are not compiled into it.

The library is the lower layer and never imports the upper one.

```mermaid
flowchart TB
  subgraph devices[Devices]
    cpe[CWMP CPE]
    agent[USP Agent]
  end

  subgraph binary[Binary only]
    cfg[Config file]
    api[HTTP API]
    outputs[Event outputs<br/>NATS, webhook, SSE]
  end

  subgraph library[Library]
    subgraph inputs[Listeners]
      cwmpl[CWMP listener<br/>HTTP or HTTPS]
      wsl[USP WebSocket listener]
      mqttc[USP MQTT client]
      bulkl[Bulk data collector]
    end
    admit[Inform admission]
    auth[Authentication]
    engine[CWMP session engine]
    cr[Connection requester]
    hub[USP agent hub]
    sink{{Event sink}}
    subgraph stores[Stores, each an interface]
      creds[(Credentials)]
      devs[(Devices)]
      queue[(Pending commands)]
      sess[(Sessions)]
    end
  end

  cpe -- Inform, RPC responses --> cwmpl
  cwmpl --> admit --> auth --> engine
  cr -- connection request --> cpe
  agent <--> wsl
  agent <--> broker[(MQTT broker)] <--> mqttc
  wsl --> hub
  mqttc --> hub
  cpe -- bulk data reports --> bulkl
  bulkl --> sink

  api -- CWMP commands --> queue
  queue --> engine
  api -- connection request --> cr
  api -- USP requests --> hub

  engine --> sink
  hub --> sink
  sink --> outputs

  auth --- creds
  bulkl --- creds
  engine --- sess
  engine --- devs
  cr --- devs
  cfg -.-> inputs
  cfg -.-> outputs
```

## Components

### Listeners

A listener is one address with its own transport settings. Several can
run at once, so a deployment can serve old devices on one port and
current ones on another without weakening either.

| Listener | Speaks | Notes |
| --- | --- | --- |
| CWMP | HTTP or HTTPS | TLS is optional per listener, with its own minimum version. Client certificates can be required. |
| USP WebSocket | WS or WSS | The agent connects to muster. |
| USP MQTT | MQTT client | muster connects to the operator's broker, as a USP Controller does. MQTT 3.1.1 with the reply-to topic convention, through muster's own client (`mqtt`) and `usp.Controller.ServeMQTT`, so a host importing the library gets it with no MQTT dependency. |

A listener that sits behind a proxy names the proxies it trusts. Only
then is a forwarded client address believed, from `X-Forwarded-For` or
the PROXY protocol. See [configuration](configuration.md).

### Inform admission

A bounded gate in front of the CWMP session engine. A request that looks
like an Inform takes a slot or is turned away with a 503 before it is
parsed, so shedding load costs less than serving it. A separate reserve
keeps a share of slots for `0 BOOTSTRAP`, so a device that has just been
reset is not starved by a fleet that is merely busy.

Nothing sits ahead of this gate except reading the request body.

### Authentication

CWMP devices authenticate with HTTP Digest or Basic. A listener can
also require a TLS client certificate, which admits the connection but
not the device. USP agents authenticate on the WebSocket upgrade with a
password, a client certificate fingerprint, or both. Credentials come
from the credential store. A device that fails is refused and an
`auth.failed` event is emitted.

### CWMP session engine

Owns the session: Inform, InformResponse, then the device's empty POST,
then requests to the device one at a time until there is nothing left to
send, then a 204. It answers the RPCs a device may send on its own
(`TransferComplete`, `DUStateChangeComplete`, `RequestDownload`,
`GetRPCMethods`) and emits an event for each.

The engine does not decide what to send. Something drives it:

- In the binary, the driver takes commands from the pending command
  store, in order, and holds the session open for a configurable idle
  period in case more arrive.
- In a library user, the driver is the host's own code. See
  [the session contract](#the-session-contract).

A session lives in the process that holds its HTTP exchange. With more
than one instance, a load balancer keeps a session's requests on one
instance using the session cookie.

### Connection requester

Asks a device to open a session now, using the connection request URL
and credential the device reported. HTTP connection requests only. A
device behind NAT that cannot be reached this way connects at its next
periodic Inform.

### USP agent hub

Tracks which agents are connected and through which transport, sends a
request to an agent, and matches the response to the request by message
ID. A request that gets no response within its wait is reported as
timed out and forgotten. A `Notify` is answered where the agent asks for
a response and always emitted as an event. A `Register` or `Deregister`
from a USP Service is accepted for every path.

A Record is accepted only when its `from_id` is the agent its transport
admitted and its `to_id` is this controller.

A host that matches responses itself, across processes, sends with
`Send` and reads each response from `ResponseUnmatched`; `RequestID`
chooses the `msg_id`; `AckNotify` can leave a Notify unacknowledged so
the agent sends it again. `AcceptAnyToID`, `KeepOpenOnDisconnect`,
`AnswerOnAnyLink` and `QuietRefusals` behave as Herder does, and are
off by default.

USP has no queue here. An agent that is not reachable cannot be sent a
request, and the caller is told so.

### Bulk data collector

A CWMP device's Bulk Data profile posts its reports over HTTP, outside
any session, so the collector is a listener of its own: the burst of
retained reports a fleet delivers after an outage cannot crowd the CWMP
endpoint. A report is identified by the credential it presents and
nothing else, a collection delivered twice is emitted once, and per
device and in total the collector bounds what it will take, answering
`429` or `503` so the device keeps the report and delivers it again.
Decoding is shared with USP, where an agent carries the same JSON report
in a Notify.

A mirror can forward a copy of each accepted report, unchanged, to a
service the devices cannot reach themselves, such as an analytics
service on a network where the ACS is the only address a gateway may
talk to. It never slows or fails a report.

### Event sink

Every component reports through one sink. A library user receives typed
Go values. The binary encodes each event once and hands the bytes to
every output. See [events](events.md).

An output has a bounded buffer. When it is full the oldest event is
dropped and counted. An output never delays or fails a device's request.

### Stores

Each is a small interface with an in-memory implementation. The binary
adds a file-backed one so a restart does not lose credentials or the
device list.

| Store | Holds | Why muster needs it |
| --- | --- | --- |
| Credentials | What a device presents, and what muster presents on a connection request | To authenticate both directions |
| Devices | Identity, connection request URL, last contact | To reach a device and to list what has connected |
| Pending commands | CWMP commands waiting for a session, each with an expiry | A CWMP device is only reachable while it is in session |
| Sessions | The state of each open CWMP session | To continue a session across HTTP requests |

That is all the state there is. There is no parameter cache, no history,
no schedule and no desired configuration.

## What muster does not do

- **Retry.** A request is sent once. A fault is a result.
- **Translate.** Parameter paths go to the device as given and come back
  as reported. There is no canonical naming and no vendor mapping.
- **Decide.** Nothing happens to a device unless a caller asks for it.
  There are no provisioning scripts, no jobs and no firmware campaigns.
- **Remember.** Parameter values are returned to the caller and emitted
  as events, not kept.
- **Unify the protocols.** CWMP and USP are exposed as they are. A
  caller that wants one model over both builds it.

## The session contract

This is what a library user implements to drive CWMP sessions. It is the
same contract the binary's own driver uses.

```go
package cwmp

// Driver decides what is sent to a CPE during a session. Drive is
// called once per session, when the CPE is ready for the ACS's
// requests. The session ends when Drive returns.
type Driver[A any] interface {
	Drive(ctx context.Context, s *Session[A]) error
}

// Session is an open CWMP session with one CPE. A is what the
// Authenticator returned when it admitted the CPE.
type Session[A any] struct { /* ... */ }

func (s *Session[A]) Device() inform.DeviceID
func (s *Session[A]) Inform() *inform.Request
func (s *Session[A]) Admission() A

// Do sends one RPC and returns the CPE's response. A CWMP fault is
// returned as *Fault and the session stays usable. Any other error
// means the session is over.
func (s *Session[A]) Do(ctx context.Context, req rpc.Request) (*Response, error)

// Call is Do followed by one of the rpc Parse functions.
func Call[A, R any](ctx context.Context, s *Session[A], req rpc.Request, parse func([]byte) (*R, error)) (*R, error)
```

`ctx` is cancelled when the CPE goes away, a timeout passes or the
server shuts down. A panicking driver ends its own session only. `Do`
is not safe for concurrent use: a CWMP session carries one request at
a time.

A host with more to do than drive sessions has these, each optional,
all unused by the binary:

- `Config.OnInform` runs once the Inform is authenticated and before it
  is answered, where a host records the device or refuses it with a
  response of its own.
- `Config.Relay` forwards a request for a session held by another
  instance, and announces a new session so another instance ends the
  device's earlier one, for a load balancer that does not keep a session
  on one instance.
- `Session.DoID` sends an RPC under a `cwmp:ID` the host chooses.
- `Config.AcceptOutsideSession` and `Config.ContinueOnEmptyAnswer`
  accept what a stricter ACS refuses, as Herder does.

Compound operations are the driver's to build. Adding an object and then
setting its parameters is two calls to `Do`, with the driver deciding
what to do if the second one faults.

USP has no session to drive. The contract is a request and a
notification handler:

```go
package usp

// Controller sends requests to agents and receives their notifications
// through a Sink. A is what the AgentAuthenticator returned.
type Controller[A any] struct { /* ... */ }

// Request sends req to the agent and returns its response. The
// controller writes the header and the record. An Error message from
// the agent is returned as *Error; an agent with no open transport is
// ErrNotConnected.
func (c *Controller[A]) Request(ctx context.Context, endpointID string, req *uspmsg.Request) (*uspmsg.Response, error)
```

## Performance rules

These hold for every change:

- Admission happens before parsing.
- Events are encoded once, off the request path.
- A session exchange inside one process is a function call and a channel
  send. It does not cross a broker.
- No reflection and no untyped maps on the path of a device's request.
