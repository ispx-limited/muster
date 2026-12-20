// Package store is the binary's record of what has connected and the
// credentials devices present: CWMP devices, USP agents, and a
// credential for each. It is one SQLite file, or an in-memory database
// when no path is given.
//
// Nothing a device reports is kept beyond what is needed to reach it
// again (the connection request URL) and to list it (when it was last
// seen, from where).
//
// Passwords are sealed with AES-256-GCM under a key the operator
// supplies, so the file alone does not give them away. A file store
// without a key holds no credentials.
package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var (
	// ErrNotFound means no such device or agent.
	ErrNotFound = errors.New("store: not found")
	// ErrNoKey means a credential cannot be stored without a key.
	ErrNoKey = errors.New("store: credentials need a store key")
)

const schema = `
CREATE TABLE IF NOT EXISTS cwmp_devices (
	id                     TEXT PRIMARY KEY,
	oui                    TEXT NOT NULL,
	product_class          TEXT NOT NULL,
	serial_number          TEXT NOT NULL,
	manufacturer           TEXT NOT NULL,
	first_seen             INTEGER NOT NULL,
	last_inform            INTEGER NOT NULL,
	last_event_codes       TEXT NOT NULL,
	source_address         TEXT NOT NULL,
	connection_request_url TEXT NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS cwmp_devices_recent ON cwmp_devices (last_inform DESC, id);
CREATE TABLE IF NOT EXISTS cwmp_credentials (
	device_id TEXT PRIMARY KEY,
	sealed    BLOB NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS usp_agents (
	endpoint_id    TEXT PRIMARY KEY,
	first_seen     INTEGER NOT NULL,
	last_seen      INTEGER NOT NULL,
	source_address TEXT NOT NULL,
	transport      TEXT NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS usp_agents_recent ON usp_agents (last_seen DESC, endpoint_id);
CREATE TABLE IF NOT EXISTS usp_credentials (
	endpoint_id TEXT PRIMARY KEY,
	sealed      BLOB NOT NULL
) WITHOUT ROWID;
`

// Store is the binary's record.
type Store struct {
	db   *sql.DB
	aead cipher.AEAD

	// Sightings are written by one goroutine in batches, so a device's
	// request never waits on the disk. Within a batch the latest
	// sighting of each device wins.
	mu       sync.Mutex
	cwmpSeen map[string]CWMPDevice
	uspSeen  map[string]USPAgent
	flush    chan struct{}
	stop     chan struct{}
	stopped  chan struct{}
}

// Open opens the store at path, or an in-memory one when path is empty.
// key is 32 bytes for AES-256, or nil. An in-memory store needs no key
// to hold credentials, since they never reach a disk.
func Open(path string, key []byte) (*Store, error) {
	dsn := "file::memory:"
	if path != "" {
		dsn = "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: SQLite has one writer, and an in-memory database
	// exists only on the connection that made it.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: schema: %w", err)
	}

	s := &Store{
		db:       db,
		cwmpSeen: make(map[string]CWMPDevice),
		uspSeen:  make(map[string]USPAgent),
		flush:    make(chan struct{}, 1),
		stop:     make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	switch {
	case key != nil:
		if len(key) != 32 {
			db.Close()
			return nil, fmt.Errorf("store: key must be 32 bytes, got %d", len(key))
		}
		block, _ := aes.NewCipher(key)
		s.aead, _ = cipher.NewGCM(block)
	case path == "":
		k := make([]byte, 32)
		_, _ = rand.Read(k)
		block, _ := aes.NewCipher(k)
		s.aead, _ = cipher.NewGCM(block)
	}
	go s.writer()
	return s, nil
}

// Close writes pending sightings and closes the database.
func (s *Store) Close() error {
	close(s.stop)
	<-s.stopped
	return s.db.Close()
}

// Flush writes pending sightings now.
func (s *Store) Flush() error { return s.writeSightings() }

func (s *Store) writer() {
	defer close(s.stopped)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
		case <-s.flush:
		case <-s.stop:
			_ = s.writeSightings()
			return
		}
		_ = s.writeSightings()
	}
}

const flushAt = 1000

func (s *Store) nudge(pending int) {
	if pending >= flushAt {
		select {
		case s.flush <- struct{}{}:
		default:
		}
	}
}

func (s *Store) seal(v any) ([]byte, error) {
	if s.aead == nil {
		return nil, ErrNoKey
	}
	plain, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, plain, nil), nil
}

func (s *Store) open(sealed []byte, v any) error {
	if s.aead == nil {
		return ErrNoKey
	}
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return errors.New("store: sealed value too short")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return errors.New("store: credential does not open with this key")
	}
	return json.Unmarshal(plain, v)
}

// Cursor pagination is by (time, id), newest first.
func encodeCursor(t int64, id string) string { return fmt.Sprintf("%d:%s", t, id) }

func decodeCursor(c string) (int64, string, bool) {
	ts, id, ok := strings.Cut(c, ":")
	if !ok {
		return 0, "", false
	}
	var t int64
	if _, err := fmt.Sscan(ts, &t); err != nil {
		return 0, "", false
	}
	return t, id, true
}

func (s *Store) writeSightings() error {
	s.mu.Lock()
	cwmp, usp := s.cwmpSeen, s.uspSeen
	if len(cwmp) == 0 && len(usp) == 0 {
		s.mu.Unlock()
		return nil
	}
	s.cwmpSeen = make(map[string]CWMPDevice, len(cwmp))
	s.uspSeen = make(map[string]USPAgent, len(usp))
	s.mu.Unlock()

	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range cwmp {
		codes, _ := json.Marshal(d.LastEventCodes)
		// A device that reports no connection request URL keeps the
		// last one it did.
		if _, err := tx.ExecContext(ctx, `
INSERT INTO cwmp_devices (id, oui, product_class, serial_number, manufacturer, first_seen, last_inform, last_event_codes, source_address, connection_request_url)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
	manufacturer = excluded.manufacturer,
	last_inform = excluded.last_inform,
	last_event_codes = excluded.last_event_codes,
	source_address = excluded.source_address,
	connection_request_url = CASE WHEN excluded.connection_request_url = '' THEN cwmp_devices.connection_request_url ELSE excluded.connection_request_url END`,
			d.ID, d.OUI, d.ProductClass, d.SerialNumber, d.Manufacturer,
			d.LastInform.UnixMilli(), d.LastInform.UnixMilli(), string(codes), d.SourceAddress, d.ConnectionRequestURL); err != nil {
			return err
		}
	}
	for _, a := range usp {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO usp_agents (endpoint_id, first_seen, last_seen, source_address, transport)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (endpoint_id) DO UPDATE SET
	last_seen = excluded.last_seen,
	source_address = excluded.source_address,
	transport = excluded.transport`,
			a.EndpointID, a.LastSeen.UnixMilli(), a.LastSeen.UnixMilli(), a.SourceAddress, a.Transport); err != nil {
			return err
		}
	}
	return tx.Commit()
}
