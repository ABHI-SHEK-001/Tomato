package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/registry"
)

type policyDocument struct {
	Identities map[string]policyGrant `json:"identities"`
}

type policyGrant struct {
	Register []string `json:"register"`
	Read     []string `json:"read"`
	CIDRs    []string `json:"cidrs"`
	Hosts    []string `json:"hosts"`
	Ports    []int    `json:"ports"`
}

func LoadPolicy(path string) (*registry.Policy, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open policy: %w", err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()

	var document policyDocument
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("decode policy: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("policy must contain exactly one JSON document")
	}
	if len(document.Identities) == 0 {
		return nil, fmt.Errorf("policy identities cannot be empty")
	}

	grants := make(map[string]registry.Grant, len(document.Identities))
	for principal, item := range document.Identities {
		prefixes := make([]netip.Prefix, 0, len(item.CIDRs))
		for _, raw := range item.CIDRs {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil {
				return nil, fmt.Errorf("identity %q has invalid CIDR %q: %w", principal, raw, err)
			}
			prefixes = append(prefixes, prefix.Masked())
		}
		grants[principal] = registry.Grant{
			Register: item.Register,
			Read:     item.Read,
			Prefixes: prefixes,
			Hosts:    item.Hosts,
			Ports:    item.Ports,
		}
	}
	return registry.NewPolicy(grants)
}
