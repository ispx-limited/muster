package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispx-limited/muster/cwmp/auth"
	"github.com/ispx-limited/muster/usp"
)

var ctx = context.Background()

func key(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b
	}
	return k
}

func TestCWMPDevices(t *testing.T) {
	s, err := Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for i, id := range []string{"A-1", "A-2", "A-3"} {
		s.SawCWMP(CWMPDevice{ID: id, OUI: "A", SerialNumber: id[2:], LastInform: base.Add(time.Duration(i) * time.Minute),
			LastEventCodes: []string{"2 PERIODIC"}, ConnectionRequestURL: "http://cpe/" + id})
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	// A later Inform without a URL keeps the one on record.
	s.SawCWMP(CWMPDevice{ID: "A-1", OUI: "A", SerialNumber: "1", LastInform: base.Add(time.Hour), LastEventCodes: []string{"1 BOOT"}})
	s.Flush()

	d, err := s.CWMPDevice(ctx, "A-1")
	if err != nil {
		t.Fatal(err)
	}
	if d.ConnectionRequestURL != "http://cpe/A-1" || !d.FirstSeen.Equal(base) || !d.LastInform.Equal(base.Add(time.Hour)) || d.LastEventCodes[0] != "1 BOOT" {
		t.Errorf("device = %+v", d)
	}

	page, next, err := s.CWMPDevices(ctx, "", 2)
	if err != nil || len(page) != 2 || page[0].ID != "A-1" || page[1].ID != "A-3" || next == "" {
		t.Fatalf("page 1 = %v %q %v", ids(page), next, err)
	}
	page, next, err = s.CWMPDevices(ctx, next, 2)
	if err != nil || len(page) != 1 || page[0].ID != "A-2" || next != "" {
		t.Fatalf("page 2 = %v %q %v", ids(page), next, err)
	}

	if err := s.ForgetCWMPDevice(ctx, "A-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CWMPDevice(ctx, "A-2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after forget: %v", err)
	}
	if err := s.ForgetCWMPDevice(ctx, "A-2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("forget twice: %v", err)
	}
}

func ids(ds []CWMPDevice) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.ID
	}
	return out
}

func TestCredentialsAreSealedAndSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "muster.db")
	s, err := Open(path, key(7))
	if err != nil {
		t.Fatal(err)
	}
	want := CWMPCredential{Username: "cpe", Password: "s3cret", ConnectionRequestUsername: "acs", ConnectionRequestPassword: "cr"}
	if err := s.SetCWMPCredential(ctx, "A-1", want); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUSPCredential(ctx, "os::A-1", USPCredential{Password: "usp-pw"}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	s.db.QueryRow(`SELECT sealed FROM cwmp_credentials`).Scan(&raw)
	if len(raw) == 0 || containsBytes(raw, "s3cret") {
		t.Error("password is readable in the file")
	}
	s.Close()

	s, err = Open(path, key(7))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.CWMPCredential(ctx, "A-1")
	if err != nil || got != want {
		t.Errorf("after reopen: %+v, %v", got, err)
	}
	c, err := s.DeviceCredential(ctx, "A-1")
	if err != nil || c != (auth.Credential{Username: "cpe", Password: "s3cret"}) {
		t.Errorf("DeviceCredential = %+v, %v", c, err)
	}
	if _, err := s.DeviceCredential(ctx, "nobody"); !errors.Is(err, auth.ErrNoCredential) {
		t.Errorf("unknown device: %v", err)
	}
	if pw, err := s.AgentPassword(ctx, "os::A-1"); err != nil || pw != "usp-pw" {
		t.Errorf("AgentPassword = %q, %v", pw, err)
	}
	if _, err := s.AgentPassword(ctx, "os::nobody"); !errors.Is(err, usp.ErrNoAgentCredential) {
		t.Errorf("unknown agent: %v", err)
	}
	s.Close()

	s, err = Open(path, key(8))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CWMPCredential(ctx, "A-1"); err == nil {
		t.Error("a different key opened the credential")
	}
}

func TestFileStoreWithoutKeyHoldsNoCredentials(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "m.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetCWMPCredential(ctx, "A-1", CWMPCredential{Password: "x"}); !errors.Is(err, ErrNoKey) {
		t.Errorf("err = %v, want ErrNoKey", err)
	}
	if _, err := Open("", key(1)[:16]); err == nil {
		t.Error("a 16-byte key was accepted")
	}
}

func TestUSPAgents(t *testing.T) {
	s, _ := Open("", nil)
	defer s.Close()
	now := time.Now().UTC().Truncate(time.Millisecond)
	s.SawUSP(USPAgent{EndpointID: "os::A-1", LastSeen: now, SourceAddress: "192.0.2.1", Transport: "websocket"})
	s.Flush()
	a, err := s.USPAgent(ctx, "os::A-1")
	if err != nil || a.Transport != "websocket" || !a.LastSeen.Equal(now) {
		t.Errorf("agent = %+v, %v", a, err)
	}
	list, next, err := s.USPAgents(ctx, "", 10)
	if err != nil || len(list) != 1 || next != "" {
		t.Errorf("list = %+v %q %v", list, next, err)
	}
	if err := s.ForgetUSPAgent(ctx, "os::A-1"); err != nil {
		t.Error(err)
	}
}

func containsBytes(b []byte, s string) bool {
	return len(s) > 0 && string(b) != "" && indexOf(string(b), s) >= 0
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}
