// Package muster is a minimal ACS for TR-069 (CWMP) and TR-369 (USP).
//
// Devices connect to it, a caller sends the RPCs, and what the devices
// report streams out as events. It holds what the protocols require to
// talk to a device (an open session, a pending request, a credential)
// and nothing else: no jobs, no provisioning scripts, no retries, no
// desired state. Those belong to whatever drives it.
//
// The protocol packages under cwmp and usp are libraries. A program that
// already has its own API and its own state imports them and drives a
// device through function calls.
package muster
