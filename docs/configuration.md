# Configuration

The binary reads one YAML file. This page shows its shape. Every value
can also be set from the environment as `MUSTER_` followed by the path
in upper case with underscores, which is how secrets are supplied.

```yaml
instance: acs-1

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

    # End to end: a proxy passes TCP through and muster checks the
    # device's certificate.
    - address: ":7550"
      proxy_protocol: true
      trusted_proxies: ["10.0.0.0/8"]
      tls:
        cert_file: /etc/muster/tls/acs.crt
        key_file: /etc/muster/tls/acs.key
        client_ca_file: /etc/muster/tls/devices-ca.crt
        client_auth: require

  auth:
    methods: [digest]          # basic, digest, certificate
  session:
    max_concurrent_informs: 512
    bootstrap_reserve: 64
    idle_hold: 2s              # how long an idle session waits for a command
    timeout: 60s
  connection_request:
    timeout: 10s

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
      controller_topic: usp/v1/controller
      agent_topic: "usp/v1/agent/{endpoint_id}"

api:
  address: "127.0.0.1:8080"
  tokens:
    - name: provisioning
      scopes: [read, command]
    - name: operator
      scopes: [read, command, admin]

store:
  path: /var/lib/muster/muster.db   # omit to keep everything in memory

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

## Listeners and TLS

A listener is plain unless it has a `tls` block. The three common
arrangements are all a matter of which fields are set:

| Arrangement | `tls` | `trusted_proxies` | `proxy_protocol` |
| --- | --- | --- | --- |
| A proxy terminates TLS | absent | the proxy's addresses | off |
| muster terminates TLS | present | absent | off |
| A proxy passes TCP through | present | the proxy's addresses | on |

A forwarded client address or client certificate is believed only when
the connection comes from a trusted proxy. From anywhere else the header
is ignored and the connection's own address is used.

Certificates are re-read when the files change. No restart is needed.

`min_version` is per listener so that a weak setting for old devices
applies only to the port those devices use.

## API tokens

Token values are not in the file. Each is read from the environment as
`MUSTER_API_TOKEN_` and the token's name in upper case. A token with no
value set is rejected at start.

| Scope | Allows |
| --- | --- |
| `read` | List and read devices, agents and commands, and stream events |
| `command` | Send requests to devices |
| `admin` | Set credentials and forget devices |

The API listens on localhost unless told otherwise, and refuses every
call without a token.

## Outputs

An output has a `type`, its own connection settings, an optional list of
event `types` to take, and a `buffer`. Outputs are independent: a slow
one does not hold back another.

The first version has `nats` and `webhook`. The API's event stream
needs no output.
