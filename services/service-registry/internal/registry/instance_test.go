package registry

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func validRegistration() Registration {
	return Registration{
		ServiceName:  "order-service",
		InstanceID:   "3f2b8c1a-9d4e-4f6a-8b2c-1a2b3c4d5e6f",
		Host:         "10.0.0.5",
		Port:         8443,
		Version:      "1.0.0",
		Zone:         "zone-a",
		Capabilities: []string{"http"},
	}
}

func TestNormalizeRejectsBadInput(t *testing.T) {
	tests := map[string]func(*Registration){
		"service name":    func(r *Registration) { r.ServiceName = "Order_Service" },
		"instance id":     func(r *Registration) { r.InstanceID = "abc" },
		"empty host":      func(r *Registration) { r.Host = "" },
		"host with port":  func(r *Registration) { r.Host = "10.0.0.5:80" },
		"url as host":     func(r *Registration) { r.Host = "http://orders" },
		"unspecified":     func(r *Registration) { r.Host = "0.0.0.0" },
		"multicast":       func(r *Registration) { r.Host = "224.0.0.1" },
		"metadata range":  func(r *Registration) { r.Host = "169.254.169.254" },
		"mapped ipv4":     func(r *Registration) { r.Host = "::ffff:10.0.0.5" },
		"short ip form":   func(r *Registration) { r.Host = "127.1" },
		"hex ip form":     func(r *Registration) { r.Host = "0x7f000001" },
		"port zero":       func(r *Registration) { r.Port = 0 },
		"port too large":  func(r *Registration) { r.Port = 65536 },
		"version":         func(r *Registration) { r.Version = "" },
		"zone":            func(r *Registration) { r.Zone = "Zone A" },
		"capability":      func(r *Registration) { r.Capabilities = []string{"a b"} },
		"too many caps":   func(r *Registration) { r.Capabilities = make([]string, maxCapabilities+1) },
		"oversized label": func(r *Registration) { r.Host = strings.Repeat("a", 64) },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r := validRegistration()
			mutate(&r)
			if _, err := r.Normalize(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v, want ErrInvalid", err)
			}
		})
	}
}

func TestFingerprintIgnoresCapabilityOrder(t *testing.T) {
	a, b := validRegistration(), validRegistration()
	a.Capabilities = []string{"grpc", "http", "http"}
	b.Capabilities = []string{"http", "grpc"}
	original := slices.Clone(a.Capabilities)

	na, errA := a.Normalize()
	nb, errB := b.Normalize()
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	fa, errA := na.Fingerprint()
	fb, errB := nb.Fingerprint()
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if fa != fb {
		t.Fatal("equivalent registrations have different fingerprints")
	}
	if !slices.Equal(a.Capabilities, original) {
		t.Fatal("Normalize modified its input")
	}
}

func TestStatusTransitions(t *testing.T) {
	tests := []struct {
		from, to Status
		want     bool
	}{
		{StatusReady, StatusReady, true},
		{StatusReady, StatusDraining, true},
		{StatusDraining, StatusDraining, true},
		{StatusDraining, StatusReady, false},
		{StatusReady, Status("unknown"), false},
		{Status(""), StatusReady, false},
	}
	for _, tc := range tests {
		if got := tc.from.CanTransitionTo(tc.to); got != tc.want {
			t.Errorf("%q to %q: got %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
