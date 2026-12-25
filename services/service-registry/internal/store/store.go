// Package store keeps registry state in Valkey.
package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/registry"
	"github.com/valkey-io/valkey-go"
)

// Errors returned by Store, in addition to registry.ErrInvalid and
// registry.ErrForbidden.
var (
	ErrLeaseLost      = errors.New("lease unknown or expired")
	ErrConflict       = errors.New("conflicting registration")
	ErrLimit          = errors.New("instance limit reached")
	ErrWarming        = errors.New("registry is warming up")
	ErrUnavailable    = errors.New("registry state unavailable")
	ErrUnsafeEviction = errors.New("valkey maxmemory-policy must be noeviction")
)

var (
	namespacePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9:_-]{0,63}$`)
	leasePattern     = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// Config configures a Store.
type Config struct {
	Address     string
	Username    string
	Password    string
	TLS         *tls.Config // nil disables TLS to Valkey
	Namespace   string      // used as the cluster hash tag
	LeaseTTL    time.Duration
	MaxGap      time.Duration // longest maintenance pause without a warm-up
	OpTimeout   time.Duration
	MaxPerOwner int
}

func (c Config) validate() error {
	switch {
	case c.Address == "":
		return errors.New("valkey address is required")
	case !namespacePattern.MatchString(c.Namespace):
		return errors.New("invalid namespace")
	case c.LeaseTTL < time.Second:
		return errors.New("lease TTL must be at least 1s")
	case c.MaxGap < time.Second || c.MaxGap >= c.LeaseTTL:
		return errors.New("maximum gap must be at least 1s and below the lease TTL")
	case c.OpTimeout <= 0:
		return errors.New("operation timeout must be positive")
	case c.MaxPerOwner <= 0:
		return errors.New("instance limit must be positive")
	}
	return nil
}

// Lease is the result of a registration. ID is a secret: never log or list it.
type Lease struct {
	ID        string
	ExpiresAt time.Time
	Created   bool // false for an identical retry
}

// Instance is the discoverable view of a registration.
type Instance struct {
	registry.Registration
	Status        registry.Status `json:"status"`
	RegisteredAt  time.Time       `json:"registered_at"`
	LastHeartbeat time.Time       `json:"last_heartbeat"`
	ExpiresAt     time.Time       `json:"expires_at"`
}

// Snapshot is the complete set of live instances of one service.
type Snapshot struct {
	Epoch     string     `json:"epoch"`
	Revision  int64      `json:"revision"`
	Instances []Instance `json:"instances"`
}

// Store is safe for concurrent use. It connects on first use, so the process
// can start and report liveness while Valkey is down.
type Store struct {
	cfg    Config
	mu     sync.Mutex
	client valkey.Client
	closed bool
}

// New validates cfg without contacting Valkey.
func New(cfg Config) (*Store, error) {
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("store config: %w", err)
	}
	return &Store{cfg: cfg}, nil
}

// Close releases the connections.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.client != nil {
		s.client.Close()
		s.client = nil
	}
}

func (s *Store) connect(ctx context.Context) (valkey.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("%w: store closed", ErrUnavailable)
	}
	if s.client != nil {
		return s.client, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, unavailable(err)
	}
	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:      []string{s.cfg.Address},
		Username:         s.cfg.Username,
		Password:         s.cfg.Password,
		TLSConfig:        s.cfg.TLS,
		Dialer:           net.Dialer{Timeout: s.cfg.OpTimeout},
		ConnWriteTimeout: s.cfg.OpTimeout,
		DisableCache:     true,
		DisableRetry:     false,
	})
	if err != nil {
		return nil, unavailable(err)
	}
	s.client = client
	return client, nil
}

// Register creates a lease, or renews it for an identical retry. The caller
// must already have authorized principal against the registration.
func (s *Store) Register(ctx context.Context, principal string, r registry.Registration) (Lease, error) {
	r, err := r.Normalize()
	if err != nil {
		return Lease{}, err
	}
	if principal == "" {
		return Lease{}, registry.ErrForbidden
	}
	fingerprint, err := r.Fingerprint()
	if err != nil {
		return Lease{}, err
	}
	meta, err := json.Marshal(r)
	if err != nil {
		return Lease{}, fmt.Errorf("encode registration: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.OpTimeout)
	defer cancel()

	owner := ownerID(principal)
	reply, err := s.run(ctx, registerScript,
		[]string{s.key("services"), s.leasesKey(r.ServiceName), s.recordsKey(r.ServiceName),
			s.key("inst:" + r.InstanceID), s.key("owner:" + owner)},
		r.ServiceName, r.InstanceID, owner, randomHex(), fingerprint, string(meta),
		strconv.Itoa(s.cfg.MaxPerOwner))
	if err != nil {
		return Lease{}, err
	}
	if len(reply) != 3 {
		return Lease{}, errBadReply
	}
	id, errID := reply[0].ToString()
	expires, errExpires := reply[1].AsInt64()
	created, errCreated := reply[2].AsInt64()
	if err := errors.Join(errID, errExpires, errCreated); err != nil {
		return Lease{}, unavailable(err)
	}
	return Lease{ID: id, ExpiresAt: time.UnixMilli(expires), Created: created == 1}, nil
}

// Heartbeat renews a live lease and returns its new expiry. It never recreates
// a registration: ErrLeaseLost means the caller must register again.
func (s *Store) Heartbeat(ctx context.Context, principal, instanceID, leaseID string, status registry.Status) (time.Time, error) {
	if status != registry.StatusReady && status != registry.StatusDraining {
		return time.Time{}, fmt.Errorf("%w: field status", registry.ErrInvalid)
	}
	if err := checkLease(principal, instanceID, leaseID); err != nil {
		return time.Time{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.OpTimeout)
	defer cancel()

	service, err := s.serviceOf(ctx, instanceID)
	if err != nil {
		return time.Time{}, err
	}
	if service == "" {
		return time.Time{}, ErrLeaseLost
	}
	owner := ownerID(principal)
	reply, err := s.run(ctx, heartbeatScript,
		[]string{s.leasesKey(service), s.recordsKey(service), s.key("inst:" + instanceID), s.key("owner:" + owner)},
		instanceID, owner, leaseID, string(status), service)
	if err != nil {
		return time.Time{}, err
	}
	if len(reply) != 1 {
		return time.Time{}, errBadReply
	}
	expires, err := reply[0].AsInt64()
	if err != nil {
		return time.Time{}, unavailable(err)
	}
	return time.UnixMilli(expires), nil
}

// Deregister removes a registration. Repeating it succeeds.
func (s *Store) Deregister(ctx context.Context, principal, instanceID, leaseID string) error {
	if err := checkLease(principal, instanceID, leaseID); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.OpTimeout)
	defer cancel()

	service, err := s.serviceOf(ctx, instanceID)
	if err != nil || service == "" {
		return err
	}
	owner := ownerID(principal)
	_, err = s.run(ctx, deregisterScript,
		[]string{s.leasesKey(service), s.recordsKey(service), s.key("inst:" + instanceID), s.key("owner:" + owner)},
		instanceID, owner, leaseID)
	return err
}

// List returns the live instances of service, ordered by instance ID. During a
// warm-up it returns ErrWarming instead of a possibly incomplete snapshot.
func (s *Store) List(ctx context.Context, service string) (Snapshot, error) {
	if !registry.ValidServiceName(service) {
		return Snapshot{}, fmt.Errorf("%w: field service_name", registry.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.OpTimeout)
	defer cancel()

	reply, err := s.run(ctx, listScript, []string{s.leasesKey(service), s.recordsKey(service)})
	if err != nil {
		return Snapshot{}, err
	}
	if len(reply) < 2 {
		return Snapshot{}, errBadReply
	}
	epoch, errEpoch := reply[0].ToString()
	revision, errRevision := reply[1].AsInt64()
	if err := errors.Join(errEpoch, errRevision); err != nil {
		return Snapshot{}, unavailable(err)
	}
	snapshot := Snapshot{Epoch: epoch, Revision: revision, Instances: make([]Instance, 0, len(reply)-2)}
	for _, message := range reply[2:] {
		instance, err := decodeInstance(message)
		if err != nil {
			return Snapshot{}, unavailable(err)
		}
		snapshot.Instances = append(snapshot.Instances, instance)
	}
	slices.SortFunc(snapshot.Instances, func(a, b Instance) int { return cmp.Compare(a.InstanceID, b.InstanceID) })
	return snapshot, nil
}

// Maintain records that the registry is operating and removes expired leases.
func (s *Store) Maintain(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.OpTimeout)
	defer cancel()

	// The tick keeps the maintenance marker fresh even with no services.
	if _, err := s.run(ctx, tickScript, nil); err != nil {
		return 0, err
	}
	client, err := s.connect(ctx)
	if err != nil {
		return 0, err
	}
	services, err := client.Do(ctx, client.B().Smembers().Key(s.key("services")).Build()).AsStrSlice()
	if err != nil {
		return 0, unavailable(err)
	}
	removed := 0
	for _, service := range services {
		reply, err := s.run(ctx, sweepScript, []string{s.leasesKey(service), s.recordsKey(service)})
		if err != nil {
			return removed, err
		}
		if len(reply) != 1 {
			return removed, errBadReply
		}
		count, err := reply[0].AsInt64()
		if err != nil {
			return removed, unavailable(err)
		}
		removed += int(count)
	}
	return removed, nil
}

// Run calls Maintain every interval until ctx is cancelled.
func (s *Store) Run(ctx context.Context, interval time.Duration, report func(removed int, err error)) error {
	if interval <= 0 || interval >= s.cfg.MaxGap {
		return errors.New("sweep interval must be positive and below the maximum gap")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		removed, err := s.Maintain(ctx)
		if ctx.Err() != nil {
			return nil
		}
		report(removed, err)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Check is the readiness test: Valkey must be reachable, must not evict keys
// and the warm-up must be over.
func (s *Store) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.OpTimeout)
	defer cancel()

	reply, err := s.run(ctx, tickScript, nil)
	if err != nil {
		return err
	}
	if len(reply) != 1 {
		return errBadReply
	}
	remaining, err := reply[0].AsInt64()
	if err != nil {
		return unavailable(err)
	}
	client, err := s.connect(ctx)
	if err != nil {
		return err
	}
	info, err := client.Do(ctx, client.B().Info().Section("memory").Build()).ToString()
	if err != nil {
		return unavailable(err)
	}
	if !strings.Contains(info, "maxmemory_policy:noeviction") {
		return ErrUnsafeEviction
	}
	if remaining > 0 {
		return ErrWarming
	}
	return nil
}

var errBadReply = fmt.Errorf("%w: unexpected script reply", ErrUnavailable)

// run executes a script and returns the reply that follows its status code.
func (s *Store) run(
	ctx context.Context,
	script *valkey.Lua,
	keys []string,
	args ...string,
) (result []valkey.ValkeyMessage, retErr error) {
	ctx, span := otel.Tracer("tomato/service-registry").Start(
		ctx, "valkey.lua",
	)
	defer func() {
		if retErr != nil {
			span.RecordError(retErr)
			span.SetStatus(codes.Error, "Valkey operation failed")
		}
		span.End()
	}()

	span.SetAttributes(
		attribute.String("db.system", "valkey"),
		attribute.String("db.operation", "EVAL"),
		attribute.String("db.namespace", s.cfg.Namespace),
	)

	client, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}

	keys = append([]string{
		s.key("epoch"),
		s.key("revision"),
		s.key("maintained"),
		s.key("warm"),
		s.key("runid"),
	}, keys...)

	args = append([]string{
		strconv.FormatInt(s.cfg.LeaseTTL.Milliseconds(), 10),
		strconv.FormatInt(s.cfg.MaxGap.Milliseconds(), 10),
		randomHex(),
	}, args...)

	reply, err := script.Exec(ctx, client, keys, args).ToArray()
	if err != nil {
		return nil, unavailable(err)
	}
	if len(reply) == 0 {
		return nil, errBadReply
	}

	code, err := reply[0].ToString()
	if err != nil {
		return nil, unavailable(err)
	}

	switch code {
	case "ok":
		return reply[1:], nil
	case "invalid":
		return nil, registry.ErrInvalid
	case "forbidden":
		return nil, registry.ErrForbidden
	case "conflict":
		return nil, ErrConflict
	case "limit":
		return nil, ErrLimit
	case "lost":
		return nil, ErrLeaseLost
	case "warming":
		return nil, ErrWarming
	default:
		return nil, errBadReply
	}
}

// serviceOf returns "" when the instance has no live lease.
func (s *Store) serviceOf(ctx context.Context, instanceID string) (string, error) {
	client, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	service, err := client.Do(ctx, client.B().Get().Key(s.key("inst:"+instanceID)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return "", nil
	}
	if err != nil {
		return "", unavailable(err)
	}
	return service, nil
}

func (s *Store) key(suffix string) string      { return "{" + s.cfg.Namespace + "}:" + suffix }
func (s *Store) leasesKey(name string) string  { return s.key("svc:" + name + ":leases") }
func (s *Store) recordsKey(name string) string { return s.key("svc:" + name + ":records") }

func decodeInstance(message valkey.ValkeyMessage) (Instance, error) {
	raw, err := message.ToString()
	if err != nil {
		return Instance{}, err
	}
	var record struct {
		Meta       string          `json:"meta"`
		Status     registry.Status `json:"status"`
		Registered int64           `json:"registered"`
		Heartbeat  int64           `json:"heartbeat"`
		Expires    int64           `json:"expires"`
	}
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return Instance{}, fmt.Errorf("decode record: %w", err)
	}
	instance := Instance{
		Status:        record.Status,
		RegisteredAt:  time.UnixMilli(record.Registered),
		LastHeartbeat: time.UnixMilli(record.Heartbeat),
		ExpiresAt:     time.UnixMilli(record.Expires),
	}
	if err := json.Unmarshal([]byte(record.Meta), &instance.Registration); err != nil {
		return Instance{}, fmt.Errorf("decode metadata: %w", err)
	}
	return instance, nil
}

func checkLease(principal, instanceID, leaseID string) error {
	if principal == "" {
		return registry.ErrForbidden
	}
	if !registry.ValidInstanceID(instanceID) {
		return fmt.Errorf("%w: field instance_id", registry.ErrInvalid)
	}
	if !leasePattern.MatchString(leaseID) {
		return fmt.Errorf("%w: field lease_id", registry.ErrInvalid)
	}
	return nil
}

// ownerID keeps arbitrary identity text out of key names.
func ownerID(principal string) string {
	sum := sha256.Sum256([]byte(principal))
	return hex.EncodeToString(sum[:])
}

func randomHex() string {
	b := make([]byte, 16)
	rand.Read(b) // never returns an error since Go 1.24
	return hex.EncodeToString(b)
}

func unavailable(err error) error {
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
