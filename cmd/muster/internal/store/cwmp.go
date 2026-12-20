package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
)

// CWMPDevice is what is recorded of a CWMP device.
type CWMPDevice struct {
	ID                   string
	OUI                  string
	ProductClass         string
	SerialNumber         string
	Manufacturer         string
	FirstSeen            time.Time
	LastInform           time.Time
	LastEventCodes       []string
	SourceAddress        string
	ConnectionRequestURL string
}

// CWMPCredential is what a device presents to muster, and what muster
// presents on a connection request.
type CWMPCredential struct {
	Username                  string `json:"username"`
	Password                  string `json:"password"`
	ConnectionRequestUsername string `json:"connection_request_username"`
	ConnectionRequestPassword string `json:"connection_request_password"`
	// BulkDataPassword admits the device's bulk data reports, presented
	// with HTTP Basic and the device's ID as the user name. Empty
	// refuses them.
	BulkDataPassword string `json:"bulkdata_password,omitempty"`
}

// SawCWMP records an Inform. It does not block; the write happens within
// a second.
func (s *Store) SawCWMP(d CWMPDevice) {
	s.mu.Lock()
	s.cwmpSeen[d.ID] = d
	n := len(s.cwmpSeen)
	s.mu.Unlock()
	s.nudge(n)
}

// CWMPDevice returns one device.
func (s *Store) CWMPDevice(ctx context.Context, id string) (CWMPDevice, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+cwmpColumns+` FROM cwmp_devices WHERE id = ?`, id)
	d, err := scanCWMP(row)
	if errors.Is(err, sql.ErrNoRows) {
		return CWMPDevice{}, ErrNotFound
	}
	return d, err
}

// CWMPDevices returns up to limit devices, most recently seen first,
// after cursor, and the cursor for the next page ("" on the last).
func (s *Store) CWMPDevices(ctx context.Context, cursor string, limit int) ([]CWMPDevice, string, error) {
	q := `SELECT ` + cwmpColumns + ` FROM cwmp_devices`
	args := []any{}
	if t, id, ok := decodeCursor(cursor); ok {
		q += ` WHERE (last_inform, id) < (?, ?)`
		args = append(args, t, id)
	}
	q += ` ORDER BY last_inform DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []CWMPDevice
	for rows.Next() {
		d, err := scanCWMP(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.LastInform.UnixMilli(), last.ID)
	}
	return out, next, nil
}

// ForgetCWMPDevice removes a device and its credential.
func (s *Store) ForgetCWMPDevice(ctx context.Context, id string) error {
	s.mu.Lock()
	delete(s.cwmpSeen, id)
	s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM cwmp_devices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM cwmp_credentials WHERE device_id = ?`, id); err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetCWMPCredential replaces a device's credential. The device need not
// have connected yet.
func (s *Store) SetCWMPCredential(ctx context.Context, id string, c CWMPCredential) error {
	sealed, err := s.seal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO cwmp_credentials (device_id, sealed) VALUES (?, ?)
ON CONFLICT (device_id) DO UPDATE SET sealed = excluded.sealed`, id, sealed)
	return err
}

// CWMPCredential returns a device's credential.
func (s *Store) CWMPCredential(ctx context.Context, id string) (CWMPCredential, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT sealed FROM cwmp_credentials WHERE device_id = ?`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return CWMPCredential{}, ErrNotFound
	}
	if err != nil {
		return CWMPCredential{}, err
	}
	var c CWMPCredential
	return c, s.open(sealed, &c)
}

// DeviceCredential implements auth.CredentialStore.
func (s *Store) DeviceCredential(ctx context.Context, id string) (auth.Credential, error) {
	c, err := s.CWMPCredential(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return auth.Credential{}, auth.ErrNoCredential
	}
	if err != nil {
		return auth.Credential{}, err
	}
	return auth.Credential{Username: c.Username, Password: c.Password}, nil
}

const cwmpColumns = `id, oui, product_class, serial_number, manufacturer, first_seen, last_inform, last_event_codes, source_address, connection_request_url`

type scanner interface{ Scan(...any) error }

func scanCWMP(r scanner) (CWMPDevice, error) {
	var d CWMPDevice
	var first, last int64
	var codes string
	if err := r.Scan(&d.ID, &d.OUI, &d.ProductClass, &d.SerialNumber, &d.Manufacturer, &first, &last, &codes, &d.SourceAddress, &d.ConnectionRequestURL); err != nil {
		return CWMPDevice{}, err
	}
	d.FirstSeen, d.LastInform = time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()
	_ = json.Unmarshal([]byte(codes), &d.LastEventCodes)
	return d, nil
}
