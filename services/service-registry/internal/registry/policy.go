package registry

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// ErrForbidden marks a request the caller's identity is not allowed to make.
var ErrForbidden = errors.New("forbidden")

// Limits from the SPIFFE ID specification.
const (
	maxSPIFFEIDLength    = 2048
	maxTrustDomainLength = 255
)

var pathSegmentPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// validTrustDomain requires DNS-style names. This is deliberately stricter than
// the SPIFFE specification, which also permits underscores.
func validTrustDomain(domain string) bool {
	if len(domain) > maxTrustDomainLength {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

// validateSPIFFEID accepts only canonical workload IDs of the form
// spiffe://trust-domain/path. The allowed characters exclude userinfo, ports,
// queries, fragments and percent-encoding.
func validateSPIFFEID(id string) error {
	if len(id) > maxSPIFFEIDLength {
		return errors.New("too long")
	}
	rest, ok := strings.CutPrefix(id, "spiffe://")
	if !ok {
		return errors.New("scheme must be spiffe")
	}
	domain, path, hasPath := strings.Cut(rest, "/")
	if !validTrustDomain(domain) {
		return errors.New("invalid trust domain")
	}
	// An ID without a path names the trust domain itself, not a workload.
	if !hasPath {
		return errors.New("missing workload path")
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." || !pathSegmentPattern.MatchString(segment) {
			return errors.New("invalid path")
		}
	}
	return nil
}

// canonicalHost returns an allowlist entry in the form Normalize produces.
// IP addresses are refused because only Prefixes can authorize them.
func canonicalHost(host string) (string, error) {
	if _, err := netip.ParseAddr(host); err == nil {
		return "", errors.New("IP addresses belong in Prefixes")
	}
	return normalizeHost(host)
}

// Grant lists what one workload identity may do. Empty fields grant nothing.
type Grant struct {
	Register []string       // service names it may register
	Read     []string       // service names it may discover
	Prefixes []netip.Prefix // IP ranges it may advertise
	Hosts    []string       // exact DNS names it may advertise
	Ports    []int          // ports it may advertise
}

// Policy is an immutable, default-deny authorization table keyed by the
// SPIFFE URI taken from a verified client certificate.
type Policy struct {
	grants map[string]Grant
}

// NewPolicy validates and copies grants.
func NewPolicy(grants map[string]Grant) (*Policy, error) {
	p := &Policy{grants: make(map[string]Grant, len(grants))}
	for principal, g := range grants {
		if err := validateSPIFFEID(principal); err != nil {
			return nil, fmt.Errorf("principal %q: invalid SPIFFE ID: %w", principal, err)
		}
		for _, name := range slices.Concat(g.Register, g.Read) {
			if !ValidServiceName(name) {
				return nil, fmt.Errorf("principal %q: bad service name %q", principal, name)
			}
		}
		for _, prefix := range g.Prefixes {
			if !prefix.IsValid() {
				return nil, fmt.Errorf("principal %q: invalid address range", principal)
			}
		}
		for _, port := range g.Ports {
			if port < 1 || port > 65535 {
				return nil, fmt.Errorf("principal %q: invalid port %d", principal, port)
			}
		}
		hosts := make([]string, len(g.Hosts))
		for i, h := range g.Hosts {
			host, err := canonicalHost(h)
			if err != nil {
				return nil, fmt.Errorf("principal %q: invalid host %q: %w", principal, h, err)
			}
			hosts[i] = host
		}
		p.grants[principal] = Grant{
			Register: slices.Clone(g.Register),
			Read:     slices.Clone(g.Read),
			Prefixes: slices.Clone(g.Prefixes),
			Hosts:    hosts,
			Ports:    slices.Clone(g.Ports),
		}
	}
	return p, nil
}

// AuthorizeRegister checks a normalized registration against the caller's grant.
func (p *Policy) AuthorizeRegister(principal string, r Registration) error {
	g := p.grants[principal]
	if !slices.Contains(g.Register, r.ServiceName) || !slices.Contains(g.Ports, r.Port) {
		return ErrForbidden
	}
	addr, err := netip.ParseAddr(r.Host)
	if err != nil {
		if slices.Contains(g.Hosts, r.Host) {
			return nil
		}
		return ErrForbidden
	}
	for _, prefix := range g.Prefixes {
		if prefix.Contains(addr) {
			return nil
		}
	}
	return ErrForbidden
}

// AuthorizeRead checks whether the caller may discover a service.
func (p *Policy) AuthorizeRead(principal, service string) error {
	if !slices.Contains(p.grants[principal].Read, service) {
		return ErrForbidden
	}
	return nil
}
