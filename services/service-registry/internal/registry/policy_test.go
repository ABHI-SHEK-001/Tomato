package registry

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

const orderID = "spiffe://tomato.local/order-service"

func testPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := NewPolicy(map[string]Grant{orderID: {
		Register: []string{"order-service"},
		Read:     []string{"restaurant-service"},
		Prefixes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")},
		Hosts:    []string{"Order-Service"},
		Ports:    []int{8443},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAuthorizeRegister(t *testing.T) {
	p := testPolicy(t)
	tests := []struct {
		name      string
		principal string
		mutate    func(*Registration)
		allowed   bool
	}{
		{"ip in range", orderID, func(*Registration) {}, true},
		{"allowed host", orderID, func(r *Registration) { r.Host = "order-service" }, true},
		{"unknown identity", "spiffe://tomato.local/other", func(*Registration) {}, false},
		{"another service", orderID, func(r *Registration) { r.ServiceName = "payment-service" }, false},
		{"ip out of range", orderID, func(r *Registration) { r.Host = "10.0.1.5" }, false},
		{"unlisted host", orderID, func(r *Registration) { r.Host = "evil.example" }, false},
		{"unlisted port", orderID, func(r *Registration) { r.Port = 22 }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := validRegistration()
			tc.mutate(&r)
			err := p.AuthorizeRegister(tc.principal, r)
			if tc.allowed && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.allowed && !errors.Is(err, ErrForbidden) {
				t.Fatalf("got %v, want ErrForbidden", err)
			}
		})
	}
}

func TestAuthorizeRead(t *testing.T) {
	p := testPolicy(t)
	if err := p.AuthorizeRead(orderID, "restaurant-service"); err != nil {
		t.Fatal(err)
	}
	if err := p.AuthorizeRead(orderID, "order-service"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("register permission must not imply read: %v", err)
	}
}

func TestNewPolicySPIFFEIDs(t *testing.T) {
	label := strings.Repeat("a", 63)
	prefix := strings.Repeat(label+".", 3)
	longestDomain := prefix + label                          // 255 characters
	tooLongDomain := prefix + strings.Repeat("a", 62) + ".a" // 256 characters
	valid := map[string]string{
		"simple":          orderID,
		"nested path":     "spiffe://tomato.local/ns/prod/sa/order-service",
		"mixed case path": "spiffe://tomato.local/Order.Service_1",
		"longest domain":  "spiffe://" + longestDomain + "/a",
		"inner hyphen":    "spiffe://tomato-live.local/a",
	}
	for name, id := range valid {
		t.Run("valid "+name, func(t *testing.T) {
			if _, err := NewPolicy(map[string]Grant{id: {}}); err != nil {
				t.Fatal(err)
			}
		})
	}

	invalidIDs := map[string]string{
		"empty":            "",
		"no scheme":        "order-service",
		"wrong scheme":     "https://tomato.local/order",
		"uppercase scheme": "SPIFFE://tomato.local/order",
		"no domain":        "spiffe:///order",
		"nothing":          "spiffe://",
		"uppercase domain": "spiffe://Tomato.local/order",
		"long domain":      "spiffe://" + tooLongDomain + "/order",
		"long label":       "spiffe://" + label + "a.local/order",
		"underscore":       "spiffe://tomato_local/order",
		"consecutive dots": "spiffe://tomato..local/order",
		"leading dot":      "spiffe://.tomato.local/order",
		"trailing dot":     "spiffe://tomato.local./order",
		"leading hyphen":   "spiffe://-tomato.local/order",
		"trailing hyphen":  "spiffe://tomato-.local/order",
		"last label dash":  "spiffe://tomato.local-/order",
		"non ascii":        "spiffe://tomàto.local/order",
		"userinfo":         "spiffe://user@tomato.local/order",
		"port":             "spiffe://tomato.local:443/order",
		"query":            "spiffe://tomato.local/order?a=1",
		"empty query":      "spiffe://tomato.local/order?",
		"fragment":         "spiffe://tomato.local/order#x",
		"no path":          "spiffe://tomato.local",
		"root path":        "spiffe://tomato.local/",
		"trailing slash":   "spiffe://tomato.local/order/",
		"empty segment":    "spiffe://tomato.local//order",
		"dot segment":      "spiffe://tomato.local/./order",
		"dot dot segment":  "spiffe://tomato.local/../order",
		"percent encoding": "spiffe://tomato.local/order%2Fadmin",
		"space":            "spiffe://tomato.local/order service",
		"newline":          "spiffe://tomato.local/order\n",
		"too long":         "spiffe://tomato.local/" + strings.Repeat("a", maxSPIFFEIDLength),
	}
	for name, id := range invalidIDs {
		t.Run("invalid "+name, func(t *testing.T) {
			if _, err := NewPolicy(map[string]Grant{id: {}}); err == nil {
				t.Fatalf("accepted %q", id)
			}
		})
	}
}

func TestNewPolicyRejectsBadHosts(t *testing.T) {
	hosts := map[string]string{
		"empty":         "",
		"spaces":        " orders ",
		"url":           "http://orders",
		"with port":     "orders:8443",
		"wildcard":      "*.tomato.local",
		"trailing dot":  "orders.tomato.local.",
		"empty label":   "orders..local",
		"leading dash":  "-orders",
		"underscore":    "order_service",
		"ipv4":          "10.0.0.5",
		"ipv6":          "fd00::1",
		"short ip form": "127.1",
		"long label":    strings.Repeat("a", 64),
	}
	for name, host := range hosts {
		t.Run(name, func(t *testing.T) {
			_, err := NewPolicy(map[string]Grant{orderID: {Hosts: []string{host}}})
			if err == nil {
				t.Fatalf("accepted %q", host)
			}
		})
	}
}

func TestAllowedHostMatchesNormalizedRegistration(t *testing.T) {
	r := validRegistration()
	r.Host = "ORDER-service"
	normalized, err := r.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if err := testPolicy(t).AuthorizeRegister(orderID, normalized); err != nil {
		t.Fatal(err)
	}
}
