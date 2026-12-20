# muster

A minimal ACS for TR-069 (CWMP) and TR-369 (USP), driven by an API.
Devices connect, the API sends the RPCs, events stream out.

The code is ported from Herder, our commercial ACS, so other programs
can drive devices with it.

muster holds what the protocols need to talk to a device and nothing
else. It has no jobs, no provisioning scripts, no retries and no desired
state. Those belong to whatever drives it.

## Run it

Write a config file (see [configuration](docs/configuration.md)). In a
container, set `api.address: ":8080"`: the default, localhost, would be
the container's own. Then:

```sh
export MUSTER_API_TOKEN_OPERATOR="$(openssl rand -hex 24)"
docker run -e MUSTER_API_TOKEN_OPERATOR \
  -v "$PWD/muster.yaml:/etc/muster/muster.yaml:ro" \
  -p 7547:7547 -p 127.0.0.1:8080:8080 \
  ghcr.io/ispx-limited/muster:VERSION
```

A device that has informed can then be sent RPCs:

```sh
curl -H "Authorization: Bearer $MUSTER_API_TOKEN_OPERATOR" \
  -X POST http://127.0.0.1:8080/v1/cwmp/devices/00259E-Router-ABC123/commands \
  -d '{"rpcs":[{"method":"GetParameterValues","params":{"parameter_names":["Device.DeviceInfo."]}}],
       "connection_request":true,"wait":"30s"}'
```

The API is in [`api/openapi.yaml`](api/openapi.yaml) and the events it
streams are in [events](docs/events.md).

## Status

Before 1.0, so the API and the events can still change.

- **CWMP:** sessions, every RPC in TR-069, the CPE's own RPCs, Digest and
  Basic, connection requests over HTTP.
- **USP:** the WebSocket MTP served, and MQTT 3.1.1 to the operator's
  broker. A program using the library can carry USP over any transport.
- **Bulk data:** the TR-157 HTTP collector a CWMP device's Bulk Data
  profile posts JSON reports to, and the decoder for the same report a
  USP agent sends in a Notify.
- **Not supported:** XMPP and STUN connection requests, USP over STOMP,
  USP end-to-end session contexts, CSV bulk data reports, Kafka and
  RabbitMQ outputs.

## As a library

The protocol packages are a Go library with no dependency on the binary:

| Package | What it does |
| --- | --- |
| `cwmp` | The session engine: admits and answers the Inform, acknowledges what the CPE sends, and lets a driver send RPCs |
| `cwmp/auth` | Authenticates a CPE with HTTP Digest or Basic, with failure budgets per device and per address |
| `cwmp/rpc` | Writes each ACS to CPE RPC and reads its response, and answers the RPCs a CPE sends on its own |
| `cwmp/inform` | Parses an Inform and writes the InformResponse |
| `cwmp/soap` | CWMP SOAP envelopes and faults |
| `usp` | The USP controller: agents connect over WebSocket or a transport the program runs, requests go out and are matched to their responses, notifications are reported |
| `usp/codec` | Encodes and decodes USP Records and Messages |
| `usp/endpoint` | Validates a USP Endpoint ID |
| `bulkdata` | Decodes TR-157 bulk data reports and serves the HTTP collector devices post them to |

[Architecture](docs/architecture.md) describes how they fit together and
the contract a program implements to drive a CWMP session.

## Build and test

Go, at the version in `go.mod` for the library and in `cmd/muster/go.mod`
for the binary, which is a module of its own so the library carries none
of its dependencies.

```sh
scripts/bootstrap.sh
make test
make lint
```
