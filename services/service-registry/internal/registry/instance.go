package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// ErrInvalid marks input that fails validation.
var ErrInvalid = errors.New("invalid registration")

const maxCapabilities = 16

var (
	namePattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	uuidPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	versionPattern  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)
	labelPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	digitsOrHexForm = regexp.MustCompile(`^([0-9]+|0x[0-9a-f]*)$`)
)

// Status is the state an instance reports about itself.
type Status string

const (
	StatusReady    Status = "ready"
	StatusDraining Status = "draining"
)

// CanTransitionTo reports whether an instance may move from s to next.
// Draining is one-way: a restarted process registers with a new ID.
func (s Status) CanTransitionTo(next Status) bool {
	switch s {
	case StatusReady:
		return next == StatusReady || next == StatusDraining
	case StatusDraining:
		return next == StatusDraining
	default:
		return false
	}
}

// Registration is the metadata an instance supplies when it registers.
type Registration struct {
	ServiceName  string   `json:"service_name"`
	InstanceID   string   `json:"instance_id"`
	Host         string   `json:"host"`
	Port         int      `json:"port"`
	Version      string   `json:"version"`
	Zone         string   `json:"zone"`
	Capabilities []string `json:"capabilities"`
}

// ValidServiceName reports whether name is a well-formed service name.
func ValidServiceName(name string) bool { return namePattern.MatchString(name) }

// ValidInstanceID reports whether id is a lowercase canonical UUID.
func ValidInstanceID(id string) bool { return uuidPattern.MatchString(id) }

// Normalize validates r and returns a canonical copy. r is not modified.
func (r Registration) Normalize() (Registration, error) {
	if !ValidServiceName(r.ServiceName) {
		return Registration{}, invalid("service_name")
	}
	if !ValidInstanceID(r.InstanceID) {
		return Registration{}, invalid("instance_id")
	}
	host, err := normalizeHost(r.Host)
	if err != nil {
		return Registration{}, err
	}
	r.Host = host
	if r.Port < 1 || r.Port > 65535 {
		return Registration{}, invalid("port")
	}
	if !versionPattern.MatchString(r.Version) {
		return Registration{}, invalid("version")
	}
	if !namePattern.MatchString(r.Zone) {
		return Registration{}, invalid("zone")
	}
	if len(r.Capabilities) > maxCapabilities {
		return Registration{}, invalid("capabilities")
	}
	// A non-nil slice keeps the JSON form as [] rather than null.
	caps := append([]string{}, r.Capabilities...)
	for _, c := range caps {
		if !namePattern.MatchString(c) {
			return Registration{}, invalid("capabilities")
		}
	}
	slices.Sort(caps)
	r.Capabilities = slices.Compact(caps)
	return r, nil
}

// Fingerprint identifies the metadata of a normalized registration, so an
// identical retry can be told apart from a conflicting one.
func (r Registration) Fingerprint() (string, error) {
	data, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("encode registration: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func normalizeHost(host string) (string, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" || addr.Is4In6() || addr.IsUnspecified() ||
			addr.IsMulticast() || addr.IsLinkLocalUnicast() {
			return "", invalid("host")
		}
		return addr.String(), nil
	}
	name := strings.ToLower(host)
	if len(name) == 0 || len(name) > 253 {
		return "", invalid("host")
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if !labelPattern.MatchString(label) {
			return "", invalid("host")
		}
	}
	// Reject shorthand IP forms such as 127.1 or 0x7f000001.
	if digitsOrHexForm.MatchString(labels[len(labels)-1]) {
		return "", invalid("host")
	}
	return name, nil
}

func invalid(field string) error {
	return fmt.Errorf("%w: field %s", ErrInvalid, field)
}
