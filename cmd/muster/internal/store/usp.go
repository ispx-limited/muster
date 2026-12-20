package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ispx-limited/muster/usp"
)

// USPAgent is what is recorded of a USP agent.
type USPAgent struct {
	EndpointID    string
	FirstSeen     time.Time
	LastSeen      time.Time
	SourceAddress string
	Transport     string
}

// USPCredential is what an agent presents.
type USPCredential struct {
	Password string `json:"password"`
	// CertificateFingerprint is the SHA-256 of the client certificate
	// the agent must present, in lower-case hex.
	CertificateFingerprint string `json:"certificate_fingerprint"`
}

// SawUSP records an agent's connection. It does not block.
func (s *Store) SawUSP(a USPAgent) {
	s.mu.Lock()
	s.uspSeen[a.EndpointID] = a
	n := len(s.uspSeen)
	s.mu.Unlock()
	s.nudge(n)
}

// USPAgent returns one agent.
func (s *Store) USPAgent(ctx context.Context, eid string) (USPAgent, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+uspColumns+` FROM usp_agents WHERE endpoint_id = ?`, eid)
	a, err := scanUSP(row)
	if errors.Is(err, sql.ErrNoRows) {
		return USPAgent{}, ErrNotFound
	}
	return a, err
}

// USPAgents returns up to limit agents, most recently seen first.
func (s *Store) USPAgents(ctx context.Context, cursor string, limit int) ([]USPAgent, string, error) {
	q := `SELECT ` + uspColumns + ` FROM usp_agents`
	args := []any{}
	if t, id, ok := decodeCursor(cursor); ok {
		q += ` WHERE (last_seen, endpoint_id) < (?, ?)`
		args = append(args, t, id)
	}
	q += ` ORDER BY last_seen DESC, endpoint_id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []USPAgent
	for rows.Next() {
		a, err := scanUSP(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.LastSeen.UnixMilli(), last.EndpointID)
	}
	return out, next, nil
}

// ForgetUSPAgent removes an agent and its credential.
func (s *Store) ForgetUSPAgent(ctx context.Context, eid string) error {
	s.mu.Lock()
	delete(s.uspSeen, eid)
	s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM usp_agents WHERE endpoint_id = ?`, eid)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM usp_credentials WHERE endpoint_id = ?`, eid); err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUSPCredential replaces an agent's credential.
func (s *Store) SetUSPCredential(ctx context.Context, eid string, c USPCredential) error {
	sealed, err := s.seal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO usp_credentials (endpoint_id, sealed) VALUES (?, ?)
ON CONFLICT (endpoint_id) DO UPDATE SET sealed = excluded.sealed`, eid, sealed)
	return err
}

// USPCredential returns an agent's credential.
func (s *Store) USPCredential(ctx context.Context, eid string) (USPCredential, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT sealed FROM usp_credentials WHERE endpoint_id = ?`, eid).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return USPCredential{}, ErrNotFound
	}
	if err != nil {
		return USPCredential{}, err
	}
	var c USPCredential
	return c, s.open(sealed, &c)
}

// AgentPassword implements usp.AgentCredentialStore.
func (s *Store) AgentPassword(ctx context.Context, eid string) (string, error) {
	c, err := s.USPCredential(ctx, eid)
	if errors.Is(err, ErrNotFound) || (err == nil && c.Password == "") {
		return "", usp.ErrNoAgentCredential
	}
	return c.Password, err
}

const uspColumns = `endpoint_id, first_seen, last_seen, source_address, transport`

func scanUSP(r scanner) (USPAgent, error) {
	var a USPAgent
	var first, last int64
	if err := r.Scan(&a.EndpointID, &first, &last, &a.SourceAddress, &a.Transport); err != nil {
		return USPAgent{}, err
	}
	a.FirstSeen, a.LastSeen = time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()
	return a, nil
}
