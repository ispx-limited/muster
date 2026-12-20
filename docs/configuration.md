# Configuration

The binary reads one YAML file, `/etc/muster/muster.yaml` unless
`-config` names another. `muster -check -config FILE` reads it, reports
what is wrong with it and exits.

A `${NAME}` anywhere in the file is replaced by the environment variable
`NAME` before the file is read, and a variable that is not set stops the
start. That is how secrets reach the file. API token values are never in
the file at all: see [API tokens](#api-tokens).

```yaml
instance: acs-1
log:
  level: info                  # debug, info, warn, error

cwmp:
  listeners:
    # Plain HTTP behind a proxy that terminates TLS.
    - address: ":7547"
      trusted_proxies: ["10.0.0.0/8"]

    # TLS on muster itself.
    - address: ":7548"
      tls:
        cert_file: /etc/muster/tls/acs.crt
        key_file: /etc/muster/tls/acs.key
        min_version: "1.2"

    # Devices that cannot do better than TLS 1.0, kept on their own port.
    - address: ":7549"
      tls:
        cert_file: /etc/muster/tls/acs.crt
        key_file: /etc/muster/tls/acs.key
        min_version: "1.0"

    # End to end: a proxy passes TCP through with the PROXY protocol and
    # muster checks the device's certificate.
    - address: ":7550"
      proxy_protocol: true
      trusted_proxies: ["10.0.0.0/8"]
      tls:
        cert_file: /etc/muster/tls/acs.crt
        key_file: /etc/muster/tls/acs.key
        client_ca_file: /etc/muster/tls/devices-ca.crt
        client_auth: require   # none, request, require

  auth:
    methods: [digest]          # digest, basic; empty admits every CPE
    realm: muster
    algorithm: MD5             # MD5 or SHA-256
    nonce_key: "${MUSTER_NONCE_KEY}"
    failures_per_minute: 10
  session:
    max_concurrent_informs: 512
    bootstrap_reserve: 128     # of the 512, kept for 0 BOOTSTRAP
    idle_hold: 0s              # how long an idle session waits for a command
    hold_timeout: 30s          # how long a CPE's request is held for the driver
    ttl: 5m                    # how long a session waits for the CPE's next request
    max_body_size: 4194304
  connection_request:
    timeout: 10s
  commands:
    max_queued: 16             # per device
    retain: 10m                # how long a finished command can be read

usp:
  controller_endpoint_id: "oui:00D09E:muster-1"
  websocket:
    listeners:
      - address: ":8443"
        path: /usp
        tls:
          cert_file: /etc/muster/tls/acs.crt
          key_file: /etc/muster/tls/acs.key

  mqtt:
    - url: "mqtts://broker.example.net:8883"
      client_id: muster-1
      username: muster
      password: "${MUSTER_MQTT_PASSWORD}"
      controller_topic: usp/v1/controller
      agent_topic: "usp/v1/agent/{endpoint_id}"
      reply_to: true             # false for agents subscribed to their topic exactly

bulkdata:
  listeners:
    - address: ":7557"
  realm: muster-bulkdata
  mirror:
    url: "https://analytics.example.net/ingest"
    token: "${MUSTER_MIRROR_TOKEN}"
    apps: []                   # empty mirrors every report
    queue_bytes: 8388608

api:
  address: "127.0.0.1:8080"
  max_wait: 60s
  tokens:
    - name: provisioning
      scopes: [read, command]
    - name: operator
      scopes: [read, command, admin]

metrics:
  address: "127.0.0.1:9090"    # omit to serve no metrics

store:
  path: /var/lib/muster/muster.db   # omit to keep everything in memory
  key: "${MUSTER_STORE_KEY}"

outbound:
  allow: []                    # prefixes reachable despite the address rules

outputs:
  - type: nats
    url: "nats://127.0.0.1:4222"
    subject: "muster.events.{type}"
    buffer: 10000
  - type: webhook
    url: "https://collector.example.net/muster"
    secret: "${MUSTER_WEBHOOK_SECRET}"
    types: ["muster.usp.notify", "muster.cwmp.inform"]
    buffer: 1000
```

Only one listener of any kind (CWMP, USP or bulk data) and one API
token are required. The
values shown under `cwmp.auth`, `cwmp.session`, `cwmp.connection_request`
and `cwmp.commands`, and the API's `address` and `max_wait`, are the
defaults.

## Listeners and TLS

A listener is plain unless it has a `tls` block. The three common
arrangements are a matter of which fields are set:

| Arrangement | `tls` | `trusted_proxies` | `proxy_protocol` |
| --- | --- | --- | --- |
| A proxy terminates TLS | absent | the proxy's addresses | off |
| muster terminates TLS | present | absent | off |
| A proxy passes TCP through | present | the proxy's addresses | on |

Each listener works out the client's address with its own trusted
proxies:

- **With `trusted_proxies` and no PROXY protocol,** `X-Forwarded-For`
  is believed from a trusted proxy, as far back as the proxies it lists
  are trusted. From anyone else the header is dropped.
- **With `proxy_protocol`,** only the trusted proxies may connect, each
  connection must open with a PROXY header (version 1 or 2), and the
  address in it is the client's. Any `X-Forwarded-For` is dropped, since
  only the client could have written it.

Either way, what the rest of muster sees is the client's address, which
is what failure budgets and events use.

`min_version` is per listener, so a weak setting for old devices applies
only to the port those devices use. A listener whose minimum is below
1.2 also offers the RSA key exchange suites those devices need, which
Go leaves out of its defaults.

Certificates are read again when their files change, checked at most
every ten seconds, so a renewal needs no restart.

`client_auth: require` refuses a TLS handshake without a certificate
from `client_ca_file`. For CWMP the certificate admits the connection
only: the CPE still authenticates with its credential. For USP an
agent's credential can name the certificate's fingerprint.

## Authentication

**CWMP.** `methods` lists the schemes offered, Digest first. Each device
presents the user name and password its credential holds, set with `PUT
/v1/cwmp/devices/{id}/credential`. Instances behind one load balancer
need the same `nonce_key`, so a challenge from one can be answered to
another. An empty `methods` admits every CPE, and the binary says so when
it starts.

**USP over WebSocket.** An agent is admitted by its credential: a
password presented with HTTP Basic (the user name is ignored, since an
Endpoint ID contains colons), a SHA-256 certificate fingerprint matched
against its TLS client certificate, or both. `usp.auth.disabled: true`
admits every agent and is only for a closed network.

**USP over MQTT.** The broker authenticates agents, and muster takes an
agent's identity from its topic: it subscribes to
`<controller_topic>/+/#`, and the level after the controller topic is the
agent's Endpoint ID. Agents publish to `<controller_topic>/<their
Endpoint ID>`, as the TR-369 reply-to convention lays out. This is only
sound when the broker's ACL lets each agent publish under its own
Endpoint ID and nowhere else under the controller topic. A Record whose
`from_id` does not match the topic is dropped.

An agent that gives no reply-to topic is answered on `agent_topic`, with
`{endpoint_id}` filled in. muster appends its own reply-to
(`/reply-to=<controller_topic>%2F<Endpoint ID>`) to the topic it sends
on. An agent that subscribes to its own topic exactly, and not to the
levels under it, never receives those: set `reply_to: false` for it, and
the agent answers on the controller topic it is configured with.

## Bulk data

A CWMP device with a Bulk Data profile (`Protocol` HTTP, `EncodingType`
JSON) posts its reports to `/bulkdata` on a `bulkdata` listener. Set
the profile's `HTTP.URL` to that address, `HTTP.Username` to the
device's ID as muster names it (`GET /v1/cwmp/devices`), and
`HTTP.Password` to the `bulkdata_password` in the device's credential,
`PUT /v1/cwmp/devices/{id}/credential`. The device need not have
connected over CWMP first. An app on the device posts to
`/bulkdata/<app>` with the same credential.

A report is identified by its credential and nothing else; one that
resolves to no device is answered `401`. Each new collection becomes a
`muster.bulkdata.report` [event](events.md), and a collection delivered
twice is published once. Per device the collector admits thirty reports
a minute after a burst of ten and answers `429` beyond that; a report
above 4 MiB is answered `413`; it keeps at most 100 collections of a
report and 5,000 parameters of a collection; past 256 reports at once it
answers `503`, so the device keeps the report and delivers it again.
The credential travels as HTTP Basic, so serve the listener with `tls`
or behind a proxy that terminates it.

Some devices end each report with a NUL, an ARRIS NVG578LX among
them. Trailing NULs are ignored.

With `mirror.url` set, a copy of each accepted report that brought a new
collection is posted there unchanged, with `mirror.token` as a Bearer
token and the device in `X-Device-SerialNumber` and `X-Device-OUI` (and
the app in `X-Device-App`). The mirror waits in a queue in memory of at
most `queue_bytes`, dropping the oldest when full, and sends each report
once with a five second timeout. It never slows or fails a report.

## Store

Without a `path` everything is kept in memory and lost on restart. With
one, `key` seals credentials with AES-256-GCM: 32 bytes in hex or
base64, such as the output of `openssl rand -hex 32`. A file store
without a key holds no credentials, so authenticated devices cannot be
admitted.

Commands are always in memory: they wait minutes, not days.

## API tokens

Token values are read from the environment as `MUSTER_API_TOKEN_` and
the token's name in upper case, with `-` as `_`, so `provisioning` is
`MUSTER_API_TOKEN_PROVISIONING`. Each must be at least 16 characters. A
token without its variable stops the start.

| Scope | Allows |
| --- | --- |
| `read` | List and read devices, agents and commands, and stream events |
| `command` | Send requests to devices |
| `admin` | Set credentials and forget devices |

The API listens on localhost unless told otherwise, and refuses every
call but the health check without a token.

## Metrics

With `metrics.address` set, `/metrics` there serves Prometheus counters:
Informs admitted and shed, sessions by outcome, open sessions, connected
agents, and per output the events sent, failed and dropped. It has no
authentication, so keep it on a private address.

## Outbound requests

A connection request goes to the URL the CPE reported, and a webhook to
the URL in this file. Neither reaches a loopback, link-local (including
169.254.169.254), multicast or broadcast address, checked against the
address actually dialled, and neither follows a redirect. Private
ranges, where CPEs live, are open. `outbound.allow` lists prefixes to
reach anyway, such as `127.0.0.0/8` for a lab whose CPEs run on the
same host.

## Outputs

An output has a `type`, its own connection settings, an optional list of
event `types` to take (a trailing `*` matches a prefix), and a `buffer`.
Outputs are independent: a slow one does not hold back another. See
[events](events.md) for what each sends.
