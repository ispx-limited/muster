# Changelog

## [0.2.1](https://github.com/ispx-limited/muster/compare/v0.2.0...v0.2.1) (2026-12-21)


### Fixed

* **bulkdata:** reports with trailing commas, and a collection time named ReportTimestamp, are read ([#4](https://github.com/ispx-limited/muster/issues/4)) ([e5e7d5e](https://github.com/ispx-limited/muster/commit/e5e7d5ec4bb0ac377a45e4b65dd9153e2760faf2))

## [0.2.0](https://github.com/ispx-limited/muster/compare/v0.1.0...v0.2.0) (2026-12-20)


### Added

* **usp:** the MQTT MTP is in the library, on muster's own MQTT client ([#2](https://github.com/ispx-limited/muster/issues/2)) ([57358b0](https://github.com/ispx-limited/muster/commit/57358b05302385c51a059ae4820c7bbdf77e167d))

## 0.1.0 (2026-12-20)


### Added

* **api:** queue CWMP commands until the device is in session ([6473ec7](https://github.com/ispx-limited/muster/commit/6473ec7678b42b205354cc6c35c125e9ef420353))
* **api:** report events to NATS, a webhook or a live stream ([c3ca85e](https://github.com/ispx-limited/muster/commit/c3ca85ed702a036d4077dfb14cb909a6d9bc5525))
* **api:** the HTTP API, for CWMP devices, USP agents and events ([54a7e34](https://github.com/ispx-limited/muster/commit/54a7e3422f8f998cc072f833aa3f1b15f37b0831))
* **api:** the muster binary, with its config file, listeners and TLS ([b2834bb](https://github.com/ispx-limited/muster/commit/b2834bb375d66c6240f4064e77e19b0a6c1e132e))
* **bulkdata:** the HTTP bulk data collector ([38efaad](https://github.com/ispx-limited/muster/commit/38efaad41a69c35ba1f5aec0cf30d0c54c2a294f))
* **cwmp,usp:** the wire layer, SOAP, Inform, USP codec and Endpoint IDs ([cc79d46](https://github.com/ispx-limited/muster/commit/cc79d46e4022436ecbde3a9818d273f7d0901468))
* **cwmp/rpc:** marshal and parse parameter values in a host's own type ([dda4460](https://github.com/ispx-limited/muster/commit/dda4460b2e17952da9dceb2b14e32fc71957c83a))
* **cwmp:** ask a CPE to open a session now ([017e9f0](https://github.com/ispx-limited/muster/commit/017e9f0d1cf58cd696f32e6e35afc25a2548a281))
* **cwmp:** authenticate CPEs with Digest or Basic ([954832a](https://github.com/ispx-limited/muster/commit/954832ad31399ecec4de0c08a5a0be47bb664ffd))
* **cwmp:** every TR-069 RPC, written and read ([4a5ac7f](https://github.com/ispx-limited/muster/commit/4a5ac7fb84a8d7f7bd9b69658d2860a47276f415))
* **cwmp:** seams for a host like Herder: an Inform hook, a relay between instances, chosen IDs ([0c12721](https://github.com/ispx-limited/muster/commit/0c127216a74f40f9375576603f87baf901feea78))
* **cwmp:** the session engine, driven by a caller ([37795bf](https://github.com/ispx-limited/muster/commit/37795bf41b357b9f531450e8a21cf5950325c24a))
* **usp:** a controller agents connect to over WebSocket ([0e7a56f](https://github.com/ispx-limited/muster/commit/0e7a56fc5adbfdd36422bb22c3108fa70164d350))
* **usp:** carry USP over a transport the host runs ([eafbefc](https://github.com/ispx-limited/muster/commit/eafbefcb105583051b725ba0c27372757ff23ff7))
* **usp:** reach agents through the operator's MQTT broker ([38cc882](https://github.com/ispx-limited/muster/commit/38cc882b901a51bc77a12df13e4009a10a48f1f0))


### Fixed

* **cwmp:** sessions, cookies and faults as Herder sends them ([95b5aa7](https://github.com/ispx-limited/muster/commit/95b5aa784812690e6f383c6588e74a971ac639c2))
* **cwmp:** the protocol fixes Herder made since the port started ([3c174ff](https://github.com/ispx-limited/muster/commit/3c174ffdfc49ab95a5aa2af2f5151cffe82259f7))
* **usp:** agents and connection requests answered as Herder answers them ([d19fbf7](https://github.com/ispx-limited/muster/commit/d19fbf7ee5003234d9648a15f8d57e2ca079a67f))
* **usp:** MQTT reports connected only once it is listening, and its test waits for the agent ([5a58eec](https://github.com/ispx-limited/muster/commit/5a58eec72a6c28258e4bc525010c80a01292bcf6))
