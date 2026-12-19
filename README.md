# muster

A minimal ACS for TR-069 (CWMP) and TR-369 (USP), driven by an API.
Devices connect, the API sends the RPCs, events stream out.

muster holds what the protocols need to talk to a device and nothing
else. It has no jobs, no provisioning scripts, no retries and no desired
state. Those belong to whatever drives it.

## Status

Nothing runs yet. The repo holds the project scaffold only.

## Build and test

Go, at the version in `go.mod`.

```sh
scripts/bootstrap.sh
make test
make lint
```
