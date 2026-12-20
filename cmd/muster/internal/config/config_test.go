package config

import (
	"os"
	"strings"
	"testing"
)

const sample = `
instance: acs-1
cwmp:
  listeners:
    - address: ":7547"
      trusted_proxies: ["10.0.0.0/8"]
    - address: ":7550"
      proxy_protocol: true
      trusted_proxies: ["10.0.0.0/8"]
      tls:
        cert_file: /tls/acs.crt
        key_file: /tls/acs.key
        min_version: "1.0"
        client_ca_file: /tls/ca.crt
        client_auth: require
  auth:
    methods: [digest]
  session:
    idle_hold: 2s
    hold_timeout: 30s
usp:
  controller_endpoint_id: "self::muster"
  websocket:
    listeners:
      - address: ":8443"
api:
  tokens:
    - name: provisioning
      scopes: [read, command]
store:
  path: /var/lib/muster/muster.db
  key: "${MUSTER_STORE_KEY}"
outputs:
  - type: webhook
    url: "https://collector.example.net/muster"
    secret: "${HOOK_SECRET}"
`

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

var goodEnv = map[string]string{
	"MUSTER_STORE_KEY":              strings.Repeat("ab", 32),
	"HOOK_SECRET":                   "shh",
	"MUSTER_API_TOKEN_PROVISIONING": "0123456789abcdef0123",
}

func TestParse(t *testing.T) {
	c, err := Parse([]byte(sample), env(goodEnv))
	if err != nil {
		t.Fatal(err)
	}
	if c.Instance != "acs-1" || len(c.CWMP.Listeners) != 2 || c.CWMP.Session.IdleHold.Seconds() != 2 {
		t.Errorf("config = %+v", c)
	}
	if c.API.Tokens[0].Value != goodEnv["MUSTER_API_TOKEN_PROVISIONING"] || c.Outputs[0].Secret != "shh" {
		t.Error("environment values not applied")
	}
	if c.USP.WebSocket.Listeners[0].Path != "/usp" || c.API.Address != "127.0.0.1:8080" || c.Outputs[0].Name != "webhook-1" {
		t.Error("defaults not applied")
	}
	if k, err := c.StoreKey(); err != nil || len(k) != 32 {
		t.Errorf("store key: %v", err)
	}
}

func TestParseRefusals(t *testing.T) {
	cases := []struct {
		name string
		edit func(string) string
		env  map[string]string
		want string
	}{
		{"missing variable", nil, map[string]string{"MUSTER_API_TOKEN_PROVISIONING": "0123456789abcdef"}, "MUSTER_STORE_KEY"},
		{"missing token", nil, map[string]string{"MUSTER_STORE_KEY": goodEnv["MUSTER_STORE_KEY"], "HOOK_SECRET": "x"}, "MUSTER_API_TOKEN_PROVISIONING"},
		{"short token", nil, map[string]string{"MUSTER_STORE_KEY": goodEnv["MUSTER_STORE_KEY"], "HOOK_SECRET": "x", "MUSTER_API_TOKEN_PROVISIONING": "short"}, "16 characters"},
		{"unknown field", func(s string) string { return s + "\nsurprise: 1\n" }, goodEnv, "surprise"},
		{"bad method", func(s string) string { return strings.Replace(s, "[digest]", "[certificate]", 1) }, goodEnv, "certificate"},
		{"proxy protocol without proxies", func(s string) string {
			return strings.Replace(s, "      proxy_protocol: true\n      trusted_proxies: [\"10.0.0.0/8\"]", "      proxy_protocol: true", 1)
		}, goodEnv, "proxy_protocol needs trusted_proxies"},
		{"bad duration", func(s string) string { return strings.Replace(s, "idle_hold: 2s", "idle_hold: soon", 1) }, goodEnv, "not a duration"},
		{"hold longer than timeout", func(s string) string { return strings.Replace(s, "idle_hold: 2s", "idle_hold: 40s", 1) }, goodEnv, "idle_hold"},
		{"no endpoint ID", func(s string) string {
			return strings.Replace(s, `  controller_endpoint_id: "self::muster"`+"\n", "", 1)
		}, goodEnv, "controller_endpoint_id"},
		{"bad key", nil, map[string]string{"MUSTER_STORE_KEY": "abc", "HOOK_SECRET": "x", "MUSTER_API_TOKEN_PROVISIONING": "0123456789abcdef"}, "32 bytes"},
		{"bad output", func(s string) string { return strings.Replace(s, "type: webhook", "type: kafka", 1) }, goodEnv, "kafka"},
		{"bad tls version", func(s string) string { return strings.Replace(s, `min_version: "1.0"`, `min_version: "0.9"`, 1) }, goodEnv, "min_version"},
	}
	for _, tc := range cases {
		src := sample
		if tc.edit != nil {
			src = tc.edit(src)
		}
		_, err := Parse([]byte(src), env(tc.env))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", tc.name, err, tc.want)
		}
	}
}

func TestNothingToServe(t *testing.T) {
	_, err := Parse([]byte("api:\n  tokens:\n    - name: a\n      scopes: [read]\n"), env(map[string]string{"MUSTER_API_TOKEN_A": "0123456789abcdef"}))
	if err == nil || !strings.Contains(err.Error(), "nothing to listen on") {
		t.Errorf("err = %v", err)
	}
}

// The example on the configuration page is a file that must load.
func TestDocumentedExample(t *testing.T) {
	page, err := os.ReadFile("../../../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	start := strings.Index(text, "```yaml\n")
	end := strings.Index(text[start+8:], "```")
	example := text[start+8 : start+8+end]
	c, err := Parse([]byte(example), env(map[string]string{
		"MUSTER_NONCE_KEY":              "a nonce key",
		"MUSTER_STORE_KEY":              strings.Repeat("01", 32),
		"MUSTER_WEBHOOK_SECRET":         "shh",
		"MUSTER_MQTT_PASSWORD":          "broker-password",
		"MUSTER_MIRROR_TOKEN":           "mirror-token",
		"MUSTER_API_TOKEN_PROVISIONING": "0123456789abcdef",
		"MUSTER_API_TOKEN_OPERATOR":     "fedcba9876543210",
	}))
	if err != nil {
		t.Fatalf("the documented example does not load: %v", err)
	}
	if len(c.CWMP.Listeners) != 4 || len(c.Outputs) != 2 || len(c.USP.MQTT) != 1 ||
		len(c.BulkData.Listeners) != 1 || c.BulkData.Mirror.Token != "mirror-token" {
		t.Errorf("example read as %+v", c)
	}
}

func TestBulkDataOnItsOwnAndAMirrorURLWithCredentials(t *testing.T) {
	base := "api:\n  tokens:\n    - name: ops\n      scopes: [read]\nbulkdata:\n  listeners:\n    - address: \":7557\"\n"
	lookup := env(map[string]string{"MUSTER_API_TOKEN_OPS": "0123456789abcdef"})
	if _, err := Parse([]byte(base), lookup); err != nil {
		t.Fatalf("a bulk data listener alone: %v", err)
	}
	_, err := Parse([]byte(base+"  mirror:\n    url: \"https://user:pass@analytics.example.net/ingest\"\n"), lookup)
	if err == nil || !strings.Contains(err.Error(), "bulkdata.mirror.url") {
		t.Fatalf("a mirror URL with credentials: %v", err)
	}
}
