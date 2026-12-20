# muster

A minimal ACS for TR-069 (CWMP) and TR-369 (USP), driven by an API.
Devices connect, the API sends the RPCs, events stream out.

muster holds what the protocols need to talk to a device and nothing
else. It has no jobs, no provisioning scripts, no retries and no desired
state. Those belong to whatever drives it.

## Status

Nothing runs yet. The design:

- [Architecture](docs/architecture.md): the components and what each holds
- [API contract](api/openapi.yaml): the HTTP API, as OpenAPI
- [Events](docs/events.md): the envelope and every event type
- [Configuration](docs/configuration.md): listeners, TLS and outputs

The packages ported so far, the wire layer:

| Package | What it does |
| --- | --- |
| `cwmp/soap` | CWMP SOAP envelopes and faults |
| `cwmp/inform` | Parses an Inform and writes the InformResponse |
| `cwmp` | The session engine: admits and answers the Inform, acknowledges what the CPE sends, and lets a driver send RPCs |
| `cwmp/auth` | Authenticates a CPE with HTTP Digest or Basic, with failure budgets per device and per address |
| `cwmp/rpc` | Writes each ACS to CPE RPC and reads its response, and answers the RPCs a CPE sends on its own |
| `usp` | The USP controller: agents connect over WebSocket, requests go out and are matched to their responses, notifications are reported |
| `usp/codec` | Encodes and decodes USP Records and Messages |
| `usp/endpoint` | Validates a USP Endpoint ID |

## Build and test

Go, at the version in `go.mod` for the library and in `cmd/muster/go.mod`
for the binary, which is a module of its own so the library carries none
of its dependencies.

```sh
scripts/bootstrap.sh
make test
make lint
```
