# Contributing to muster

Bug reports and code are welcome. The most useful report names the device
(vendor, model, firmware), what it sent and what muster answered: a
captured exchange is better than a description.

muster is deliberately small. It carries what the protocols need to talk
to a device and nothing else, so a change that adds jobs, retries,
provisioning or stored device state belongs in the program that drives
muster, not here. Open an issue before writing anything large.

## Build and test

Go, at the version in `go.mod` for the library and in `cmd/muster/go.mod`
for the binary.

```sh
make lint    # gofmt and go vet, as CI runs them
make test    # the library and the binary, with -race
make build   # the binary, as ./muster
```

A change to what a device sees on the wire comes with a test that pins
it, byte for byte where the device reads it.

## Commits and pull requests

Pull request titles follow Conventional Commits, `type(area): summary`,
for example `fix(cwmp): answer an empty POST after the session ended`.
The type sets the release: `feat` is a minor release, `fix` and `perf`
a patch. Pull requests are squash merged, so the title becomes the
commit.

By contributing you agree that your contribution is licensed under the
Apache License 2.0, the project's license.
