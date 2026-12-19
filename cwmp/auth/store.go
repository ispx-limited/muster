package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
)

// ErrNoCredential is what a CredentialStore returns for a device it
// holds no credential for.
var ErrNoCredential = errors.New("auth: no credential for device")

// Credential is what one device presents.
type Credential struct {
	Username string
	Password string
}

// CredentialStore reads the credential a device presents, by the
// device's ID (inform.DeviceID.ID).
type CredentialStore interface {
	DeviceCredential(ctx context.Context, deviceID string) (Credential, error)
}

// StoreVerifier admits a device that presents the one credential the
// store holds for it. Its admission is the device's ID.
type StoreVerifier struct {
	Store CredentialStore
}

// Verify implements Verifier.
func (v StoreVerifier) Verify(ctx context.Context, _ *http.Request, id Identity, p Proof) (string, error) {
	deviceID := id.ID()
	c, err := v.Store.DeviceCredential(ctx, deviceID)
	if errors.Is(err, ErrNoCredential) {
		return "", fmt.Errorf("%w: no credential for %s", ErrRefused, deviceID)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	// Both checks always run, so a wrong user name and a wrong password
	// take the same time.
	userOK := subtle.ConstantTimeCompare([]byte(c.Username), []byte(p.Username())) == 1
	passOK := p.Verify(c.Password)
	if !userOK || !passOK {
		return "", fmt.Errorf("%w: credential mismatch for %s", ErrRefused, deviceID)
	}
	return deviceID, nil
}
