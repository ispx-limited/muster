package app

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ispx-limited/muster/cmd/muster/internal/store"
	"github.com/ispx-limited/muster/usp"
)

// AgentAuth admits a USP agent by the credential the store holds for
// it. A certificate fingerprint, when set, must match the client
// certificate the agent presented; a password, when set, must be
// presented with HTTP Basic. With both set, both must hold.
type AgentAuth struct {
	Store *store.Store
}

// AuthenticateAgent implements usp.AgentAuthenticator.
func (a AgentAuth) AuthenticateAgent(r *http.Request, endpointID string) (string, error) {
	c, err := a.Store.USPCredential(r.Context(), endpointID)
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("%w: no credential for %s", usp.ErrAgentRefused, endpointID)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", usp.ErrAgentUnavailable, err)
	}
	if c.CertificateFingerprint == "" && c.Password == "" {
		return "", fmt.Errorf("%w: empty credential for %s", usp.ErrAgentRefused, endpointID)
	}
	if want := strings.ToLower(strings.ReplaceAll(c.CertificateFingerprint, ":", "")); want != "" {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			return "", fmt.Errorf("%w: %s presented no client certificate", usp.ErrAgentRefused, endpointID)
		}
		sum := sha256.Sum256(r.TLS.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(want)) != 1 {
			return "", fmt.Errorf("%w: certificate mismatch for %s", usp.ErrAgentRefused, endpointID)
		}
	}
	if c.Password != "" {
		_, presented, ok := r.BasicAuth()
		if !ok {
			return "", usp.ErrNoCredentialPresented
		}
		if subtle.ConstantTimeCompare([]byte(presented), []byte(c.Password)) != 1 {
			return "", fmt.Errorf("%w: password mismatch for %s", usp.ErrAgentRefused, endpointID)
		}
	}
	return endpointID, nil
}
