// Package auth authenticates the CPE that opens a CWMP session, with HTTP
// Digest (RFC 7616, MD5 or SHA-256) or, where it is enabled, HTTP Basic.
//
// The Authenticator does the protocol: the challenge, the signed and
// replay-checked nonce, and the failure budgets that slow password
// guessing. Deciding which passwords a device may present, and what an
// admission means, is a Verifier's. StoreVerifier is the simple one, a
// single credential per device. A host with more to decide (credentials
// being rotated, factory defaults, admission without a credential on
// first contact) supplies its own and gets back its own admission type.
package auth
