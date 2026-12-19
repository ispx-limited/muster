package auth

import "testing"

func TestRateLimiterChecksSpendNothing(t *testing.T) {
	rl := NewRateLimiter(2, 60, nil)
	defer rl.Stop()

	// A fleet behind one NAT address, all authenticating correctly:
	// the address is checked far more times than its budget and is
	// never refused.
	for i := 0; i < 1000; i++ {
		if !rl.AllowIP("203.0.113.9:1234", "") {
			t.Fatalf("check %d refused an address with no failures", i+1)
		}
		if !rl.AllowDevice("203.0.113.9:1234", "", "00259E", "SN1") {
			t.Fatalf("check %d refused a device with no failures", i+1)
		}
	}
}

func TestRateLimiterDeviceRefusedAfterItsFailures(t *testing.T) {
	rl := NewRateLimiter(3, 60, nil)
	defer rl.Stop()

	for i := 0; i < 3; i++ {
		if !rl.AllowDevice("1.2.3.4:1234", "", "00259E", "SN1") {
			t.Fatalf("device should still be allowed before failure %d", i+1)
		}
		rl.RecordFailure("1.2.3.4:1234", "", "00259E", "SN1")
	}
	if rl.AllowDevice("1.2.3.4:1234", "", "00259E", "SN1") {
		t.Error("device should be refused after exhausting its failures")
	}
	// A different device behind the same address keeps its own budget,
	// and the address budget (a hundred devices' worth) is untouched.
	if !rl.AllowDevice("1.2.3.4:1234", "", "00259E", "SN2") {
		t.Error("another device from the same address should not be refused")
	}
	if !rl.AllowIP("1.2.3.4:1234", "") {
		t.Error("one device's failures should not refuse its whole address")
	}
}

func TestRateLimiterAddressRefusedAfterManyDevicesFail(t *testing.T) {
	rl := NewRateLimiter(1, 60, nil)
	defer rl.Stop()

	// One failure each from as many devices as the address budget holds.
	for i := 0; i < addressBudgetMultiplier; i++ {
		if !rl.AllowIP("1.2.3.4:1234", "") {
			t.Fatalf("address refused after only %d failing devices", i)
		}
		rl.RecordFailure("1.2.3.4:1234", "", "00259E", "SN"+string(rune('A'+i%26))+string(rune('A'+i/26)))
	}
	if rl.AllowIP("1.2.3.4:1234", "") {
		t.Error("address should be refused once its budget is spent")
	}
	if !rl.AllowIP("5.6.7.8:1234", "") {
		t.Error("a different address should not be refused")
	}
}

func TestRateLimiterTrustedProxy(t *testing.T) {
	rl := NewRateLimiter(10, 60, []string{"10.0.0.0/8"})
	defer rl.Stop()

	// When remote is trusted, use XFF
	ip := rl.ClientIP("10.0.0.1:1234", "203.0.113.50, 10.0.0.1")
	if ip != "203.0.113.50" {
		t.Errorf("expected client IP from XFF, got %q", ip)
	}

	// When remote is not trusted, ignore XFF
	ip = rl.ClientIP("203.0.113.50:1234", "1.2.3.4")
	if ip != "203.0.113.50" {
		t.Errorf("expected remote addr IP, got %q", ip)
	}
}

func TestRateLimiterNoPort(t *testing.T) {
	rl := NewRateLimiter(5, 60, nil)
	defer rl.Stop()

	if !rl.AllowIP("1.2.3.4", "") {
		t.Error("should handle address without port")
	}
	rl.RecordFailure("1.2.3.4", "", "00259E", "SN1")
	if !rl.AllowIP("1.2.3.4", "") {
		t.Error("one failure should not refuse an address")
	}
}

func TestRateLimiterFailuresKeyedByTrustedProxyClientIP(t *testing.T) {
	rl := NewRateLimiter(1, 60, []string{"10.0.0.0/8"})
	defer rl.Stop()

	rl.RecordFailure("10.0.0.1:1234", "203.0.113.50, 10.0.0.1", "00259E", "SN1")
	if rl.AllowDevice("10.0.0.1:1234", "203.0.113.50, 10.0.0.1", "00259E", "SN1") {
		t.Fatal("expected the proxied device to be refused after its failure")
	}
	if !rl.AllowDevice("10.0.0.1:1234", "198.51.100.20, 10.0.0.1", "00259E", "SN1") {
		t.Fatal("expected the same serial behind a different proxied client to have an independent budget")
	}
}

func TestRateLimiterTrustAdmissionsPerAddress(t *testing.T) {
	rl := NewRateLimiter(10, 2, []string{"10.0.0.0/8"})
	defer rl.Stop()

	for i := 0; i < 2; i++ {
		if !rl.TakeTrustAdmission("198.51.100.7:1234", "") {
			t.Fatalf("admission %d refused inside the budget", i+1)
		}
	}
	if rl.TakeTrustAdmission("198.51.100.7:1234", "") {
		t.Error("an admission past the budget should be refused")
	}
	if !rl.TakeTrustAdmission("198.51.100.8:1234", "") {
		t.Error("another address should keep its own trust budget")
	}
	if !rl.AllowIP("198.51.100.7:1234", "") {
		t.Error("admissions on trust should not spend the address's failure budget")
	}

	// Behind a trusted proxy the budget belongs to the client, not the proxy.
	if !rl.TakeTrustAdmission("10.0.0.1:1234", "203.0.113.50, 10.0.0.1") ||
		!rl.TakeTrustAdmission("10.0.0.1:1234", "203.0.113.51, 10.0.0.1") {
		t.Error("two proxied clients should not share a trust budget")
	}

	none := NewRateLimiter(10, 0, nil)
	defer none.Stop()
	if none.TakeTrustAdmission("198.51.100.7:1234", "") {
		t.Error("a zero trust budget should admit no device")
	}
}
