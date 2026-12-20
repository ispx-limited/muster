package usp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
)

var (
	// ErrAgentRefused means the agent's credential did not admit it.
	ErrAgentRefused = errors.New("usp: agent refused")
	// ErrAgentUnavailable means credentials could not be read.
	ErrAgentUnavailable = errors.New("usp: agent credentials unavailable")
	// ErrNoCredentialPresented means the request carried no credential.
	// It is a refusal, answered with a Basic challenge.
	ErrNoCredentialPresented = fmt.Errorf("%w: no credential presented", ErrAgentRefused)
	// ErrNoAgentCredential is what an AgentCredentialStore returns for
	// an agent it holds nothing for.
	ErrNoAgentCredential = errors.New("usp: no credential for agent")
)

// AgentAuthenticator admits an agent opening a transport. endpointID is
// the Endpoint ID the agent claims; the authenticator decides whether
// the request proves it.
//
// An error wrapping ErrAgentUnavailable is answered with a 503; any
// other error with a 401.
type AgentAuthenticator[A any] interface {
	AuthenticateAgent(r *http.Request, endpointID string) (A, error)
}

// AgentCredentialStore reads the password an agent presents.
type AgentCredentialStore interface {
	AgentPassword(ctx context.Context, endpointID string) (string, error)
}

// BasicAuthenticator admits an agent presenting, with HTTP Basic, the
// one password the store holds for its Endpoint ID. The Basic user name
// is not read: an Endpoint ID such as os::00259E-ABC contains colons,
// which a Basic user name cannot (RFC 7617), so agents send an empty
// one. Its admission is the Endpoint ID.
type BasicAuthenticator struct {
	Store AgentCredentialStore
}

// AuthenticateAgent implements AgentAuthenticator.
func (b BasicAuthenticator) AuthenticateAgent(r *http.Request, endpointID string) (string, error) {
	_, presented, ok := r.BasicAuth()
	if !ok {
		return "", ErrNoCredentialPresented
	}
	want, err := b.Store.AgentPassword(r.Context(), endpointID)
	if errors.Is(err, ErrNoAgentCredential) {
		return "", fmt.Errorf("%w: no credential for %s", ErrAgentRefused, endpointID)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAgentUnavailable, err)
	}
	if subtle.ConstantTimeCompare([]byte(presented), []byte(want)) != 1 {
		return "", fmt.Errorf("%w: wrong password for %s", ErrAgentRefused, endpointID)
	}
	return endpointID, nil
}
