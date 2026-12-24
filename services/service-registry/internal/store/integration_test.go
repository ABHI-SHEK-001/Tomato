//go:build integration

package store

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/registry"
)

const (
	alice = "spiffe://tomato.local/order-service"
	bob   = "spiffe://tomato.local/payment-service"
	svc   = "order-service"
)

var ctx = context.Background()

func config(t *testing.T) Config {
	t.Helper()
	address := os.Getenv("TOMATO_TEST_VALKEY_ADDR")
	if address == "" {
		t.Fatal("TOMATO_TEST_VALKEY_ADDR is not set")
	}
	cfg := unitConfig()
	cfg.Address = address
	cfg.Password = os.Getenv("TOMATO_TEST_VALKEY_PASSWORD")
	cfg.Namespace = "test:" + randomHex()
	cfg.OpTimeout = 2 * time.Second
	return cfg
}

func open(t *testing.T, cfg Config) *Store {
	t.Helper()
	s, err := New(cfg)
	must(t, err)
	t.Cleanup(s.Close)
	return s
}

// newStore returns a store on an empty namespace with the warm-up finished.
func newStore(t *testing.T, change ...func(*Config)) *Store {
	t.Helper()
	cfg := config(t)
	for _, f := range change {
		f(&cfg)
	}
	s := open(t, cfg)
	t.Cleanup(func() { wipe(t, s) }) // runs before Close
	_, err := s.Maintain(ctx)
	must(t, err)
	endWarmup(t, s)
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// raw sends one command directly, to set up states that would otherwise need
// real time to pass.
func raw(t *testing.T, s *Store, args ...string) []string {
	t.Helper()
	client, err := s.connect(ctx)
	must(t, err)
	result := client.Do(ctx, client.B().Arbitrary(args[0]).Args(args[1:]...).Build())
	must(t, result.Error())
	if args[0] != "KEYS" {
		return nil
	}
	keys, err := result.AsStrSlice()
	must(t, err)
	return keys
}

func wipe(t *testing.T, s *Store) {
	t.Helper()
	for _, key := range raw(t, s, "KEYS", s.key("*")) {
		raw(t, s, "DEL", key)
	}
}

func endWarmup(t *testing.T, s *Store) { raw(t, s, "SET", s.key("warm"), "0") }

// age expires a lease without sweeping it.
func age(t *testing.T, s *Store, id string) {
	raw(t, s, "ZADD", s.leasesKey(svc), "XX", "1", id)
	raw(t, s, "DEL", s.key("inst:"+id))
}

func newRegistration() registry.Registration {
	h := randomHex()
	return registry.Registration{
		ServiceName: svc,
		InstanceID:  h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:],
		Host:        "10.0.0.5", Port: 8443, Version: "1.0.0", Zone: "zone-a",
	}
}

func register(t *testing.T, s *Store) (registry.Registration, Lease) {
	t.Helper()
	r := newRegistration()
	lease, err := s.Register(ctx, alice, r)
	must(t, err)
	return r, lease
}

func list(t *testing.T, s *Store) Snapshot {
	t.Helper()
	snapshot, err := s.List(ctx, svc)
	must(t, err)
	return snapshot
}

func TestColdStartWarmsUp(t *testing.T) {
	s := open(t, config(t))
	t.Cleanup(func() { wipe(t, s) })
	_, err := s.List(ctx, svc)
	wantErr(t, err, ErrWarming)
	wantErr(t, s.Check(ctx), ErrWarming)
	register(t, s) // writes are accepted while warming
	endWarmup(t, s)
	must(t, s.Check(ctx))
	if n := len(list(t, s).Instances); n != 1 {
		t.Fatalf("instances: %d", n)
	}
}

func TestRegisterListHeartbeat(t *testing.T) {
	s := newStore(t)
	r, lease := register(t, s)
	first := list(t, s)
	if len(first.Instances) != 1 || first.Instances[0].InstanceID != r.InstanceID ||
		first.Instances[0].Status != registry.StatusReady || first.Instances[0].Capabilities == nil {
		t.Fatalf("unexpected snapshot: %+v", first)
	}

	expires, err := s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	must(t, err)
	if expires.Before(lease.ExpiresAt) || list(t, s).Revision != first.Revision {
		t.Fatal("a renewal must extend the lease without changing the revision")
	}

	_, err = s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusDraining)
	must(t, err)
	drained := list(t, s)
	if drained.Revision <= first.Revision || drained.Instances[0].Status != registry.StatusDraining {
		t.Fatalf("draining not published: %+v", drained)
	}
	_, err = s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	wantErr(t, err, ErrConflict)
}

func TestDuplicateRegistration(t *testing.T) {
	s := newStore(t)
	r, lease := register(t, s)
	revision := list(t, s).Revision

	again, err := s.Register(ctx, alice, r)
	must(t, err)
	if again.ID != lease.ID || again.Created || list(t, s).Revision != revision {
		t.Fatal("an identical retry must keep the lease and revision")
	}
	changed := r
	changed.Port = 9000
	_, err = s.Register(ctx, alice, changed)
	wantErr(t, err, ErrConflict)
	_, err = s.Register(ctx, bob, r)
	wantErr(t, err, registry.ErrForbidden)
	moved := r
	moved.ServiceName = "payment-service"
	_, err = s.Register(ctx, bob, moved)
	wantErr(t, err, ErrConflict)
}

func TestLeaseOwnership(t *testing.T) {
	s := newStore(t)
	r, lease := register(t, s)

	_, err := s.Heartbeat(ctx, bob, r.InstanceID, lease.ID, registry.StatusReady)
	wantErr(t, err, registry.ErrForbidden)
	_, err = s.Heartbeat(ctx, alice, r.InstanceID, testLease, registry.StatusReady)
	wantErr(t, err, ErrLeaseLost)
	wantErr(t, s.Deregister(ctx, bob, r.InstanceID, lease.ID), registry.ErrForbidden)
	wantErr(t, s.Deregister(ctx, alice, r.InstanceID, testLease), ErrLeaseLost)

	must(t, s.Deregister(ctx, alice, r.InstanceID, lease.ID))
	must(t, s.Deregister(ctx, alice, r.InstanceID, lease.ID))
	_, err = s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	wantErr(t, err, ErrLeaseLost)
	if len(list(t, s).Instances) != 0 {
		t.Fatal("instance still listed")
	}
}

func TestExpiredIsHiddenAndNeverRevived(t *testing.T) {
	s := newStore(t)
	r, old := register(t, s)
	before := list(t, s).Revision
	age(t, s, r.InstanceID)

	after := list(t, s) // no sweeper has run
	if len(after.Instances) != 0 || after.Revision <= before {
		t.Fatalf("expired instance visible: %+v", after)
	}
	_, err := s.Heartbeat(ctx, alice, r.InstanceID, old.ID, registry.StatusReady)
	wantErr(t, err, ErrLeaseLost)

	fresh, err := s.Register(ctx, alice, r)
	must(t, err)
	if fresh.ID == old.ID || !fresh.Created {
		t.Fatal("expected a new lease")
	}
	wantErr(t, s.Deregister(ctx, alice, r.InstanceID, old.ID), ErrLeaseLost)
}

func TestMaintainRemovesExpired(t *testing.T) {
	s := newStore(t)
	r, _ := register(t, s)
	register(t, s)
	age(t, s, r.InstanceID)
	removed, err := s.Maintain(ctx)
	must(t, err)
	if removed != 1 || len(list(t, s).Instances) != 1 {
		t.Fatalf("removed %d", removed)
	}
}

func TestRealExpiryWithSweeper(t *testing.T) {
	s := newStore(t, func(c *Config) { c.LeaseTTL, c.MaxGap = 2*time.Second, time.Second })
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error)
	removed := make(chan int, 100)
	register(t, s)
	go func() {
		done <- s.Run(runCtx, 100*time.Millisecond, func(n int, err error) {
			if n > 0 && err == nil {
				removed <- n
			}
		})
	}()
	select {
	case <-removed:
	case <-time.After(5 * time.Second):
		t.Error("lease was not swept")
	}
	cancel()
	must(t, <-done)
}

func TestInstanceLimit(t *testing.T) {
	s := newStore(t, func(c *Config) { c.MaxPerOwner = 2 })
	r, lease := register(t, s)
	register(t, s)
	_, err := s.Register(ctx, alice, newRegistration())
	wantErr(t, err, ErrLimit)
	must(t, s.Deregister(ctx, alice, r.InstanceID, lease.ID))
	register(t, s)
}

// withTTL opens a second store on the same state with a different lease TTL, as
// during a rolling configuration change.
func withTTL(t *testing.T, s *Store, ttl time.Duration) *Store {
	t.Helper()
	cfg := s.cfg
	cfg.LeaseTTL, cfg.MaxGap = ttl, time.Second
	return open(t, cfg)
}

func number(t *testing.T, s *Store, args ...string) int64 {
	t.Helper()
	client, err := s.connect(ctx)
	must(t, err)
	n, err := client.Do(ctx, client.B().Arbitrary(args[0]).Args(args[1:]...).Build()).AsInt64()
	must(t, err)
	return n
}

func ownerKey(s *Store) string { return s.key("owner:" + ownerID(alice)) }

func wantOwnerExpiry(t *testing.T, s *Store, want time.Time) {
	t.Helper()
	if got := number(t, s, "PEXPIRETIME", ownerKey(s)); got != want.UnixMilli() {
		t.Fatalf("owner index expires at %d, want %d", got, want.UnixMilli())
	}
}

func TestLimitHoldsAfterShorterLeaseExpires(t *testing.T) {
	long := newStore(t, func(c *Config) { c.MaxPerOwner = 2 })
	short := withTTL(t, long, 2*time.Second)
	_, longLease := register(t, long)
	brief, _ := register(t, short) // written last, expires first
	wantOwnerExpiry(t, long, longLease.ExpiresAt)
	_, err := long.Register(ctx, alice, newRegistration())
	wantErr(t, err, ErrLimit)

	deadline := time.After(10 * time.Second)
	for number(t, long, "EXISTS", long.key("inst:"+brief.InstanceID)) != 0 {
		select {
		case <-deadline:
			t.Fatal("short lease did not expire")
		case <-time.After(50 * time.Millisecond):
		}
	}

	register(t, long) // only the expired slot is free
	_, err = long.Register(ctx, alice, newRegistration())
	wantErr(t, err, ErrLimit)
}

func TestOwnerExpiryFollowsLatestLease(t *testing.T) {
	s := newStore(t)
	longer := withTTL(t, s, time.Minute)
	shorter := withTTL(t, s, 10*time.Second)

	first, firstLease := register(t, s)
	second, secondLease := register(t, shorter)
	wantOwnerExpiry(t, s, firstLease.ExpiresAt)

	// A renewal raises the maximum.
	raised, err := longer.Heartbeat(ctx, alice, second.InstanceID, secondLease.ID, registry.StatusReady)
	must(t, err)
	wantOwnerExpiry(t, s, raised)

	// A renewal with a shorter TTL lowers it to the other lease, not to its own.
	_, err = shorter.Heartbeat(ctx, alice, second.InstanceID, secondLease.ID, registry.StatusReady)
	must(t, err)
	wantOwnerExpiry(t, s, firstLease.ExpiresAt)

	// A retry of the registration follows the same rule.
	retried, err := longer.Register(ctx, alice, second)
	must(t, err)
	wantOwnerExpiry(t, s, retried.ExpiresAt)

	// So does deregistering the latest lease.
	must(t, s.Deregister(ctx, alice, second.InstanceID, retried.ID))
	wantOwnerExpiry(t, s, firstLease.ExpiresAt)
	must(t, s.Deregister(ctx, alice, first.InstanceID, firstLease.ID))
	if number(t, s, "EXISTS", ownerKey(s)) != 0 {
		t.Fatal("empty owner index remains")
	}
}

func TestExpiredOwnerEntriesAreNotCounted(t *testing.T) {
	s := newStore(t, func(c *Config) { c.MaxPerOwner = 2 })
	r, lease := register(t, s)

	raw(t, s, "ZADD", ownerKey(s), "1", "stale-a")
	_, err := s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	must(t, err)
	if n := number(t, s, "ZCARD", ownerKey(s)); n != 1 {
		t.Fatalf("heartbeat left %d entries", n)
	}

	raw(t, s, "ZADD", ownerKey(s), "1", "stale-b")
	register(t, s)
	_, err = s.Register(ctx, alice, newRegistration())
	wantErr(t, err, ErrLimit)
}

func TestWarmupIsNeverShortened(t *testing.T) {
	s := newStore(t)
	short := withTTL(t, s, 2*time.Second)
	_, err := s.Maintain(ctx)
	must(t, err)
	const later = "9999999999999"
	raw(t, s, "SET", s.key("warm"), later)
	raw(t, s, "SET", s.key("maintained"), "0") // a gap, seen by the short TTL
	_, err = short.Maintain(ctx)
	must(t, err)
	if got := number(t, s, "GET", s.key("warm")); got != 9999999999999 {
		t.Fatalf("warm-up moved to %d", got)
	}
}

func TestConcurrentRegisterSharesOneLease(t *testing.T) {
	s := newStore(t)
	r := newRegistration()
	leases := make([]Lease, 20)
	var wg sync.WaitGroup
	for i := range leases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := s.Register(ctx, alice, r)
			if err != nil {
				t.Error(err)
			}
			leases[i] = lease
		}()
	}
	wg.Wait()
	created := 0
	for _, l := range leases {
		if l.ID != leases[0].ID {
			t.Fatal("different lease IDs")
		}
		if l.Created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("created %d times", created)
	}
}

func TestConcurrentHeartbeatAndDeregister(t *testing.T) {
	s := newStore(t)
	r, lease := register(t, s)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
			if err != nil && !errors.Is(err, ErrLeaseLost) {
				t.Error(err)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := s.Deregister(ctx, alice, r.InstanceID, lease.ID); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	if len(list(t, s).Instances) != 0 {
		t.Fatal("a heartbeat revived the instance")
	}
}

func TestUncertainStateWarmsUp(t *testing.T) {
	tests := map[string]struct {
		damage   func(*testing.T, *Store)
		newEpoch bool
	}{
		"maintenance gap": {func(t *testing.T, s *Store) { raw(t, s, "SET", s.key("maintained"), "0") }, false},
		"valkey restart":  {func(t *testing.T, s *Store) { raw(t, s, "SET", s.key("runid"), "old") }, true},
		"data loss":       {wipe, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			register(t, s)
			before := list(t, s)
			tc.damage(t, s)
			_, err := s.List(ctx, svc)
			wantErr(t, err, ErrWarming)
			endWarmup(t, s)
			after := list(t, s)
			if (after.Epoch != before.Epoch) != tc.newEpoch {
				t.Fatalf("epoch %s -> %s", before.Epoch, after.Epoch)
			}
		})
	}
}

func TestRegistryRestartKeepsState(t *testing.T) {
	s := newStore(t)
	first := open(t, s.cfg)
	r, lease := register(t, first)
	before := list(t, first)
	first.Close()

	second := open(t, s.cfg)
	_, err := second.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	must(t, err)
	after := list(t, second)
	if after.Epoch != before.Epoch || after.Revision != before.Revision || len(after.Instances) != 1 {
		t.Fatalf("state changed: %+v", after)
	}
}

// proxy forwards to Valkey and can cut every connection.
type proxy struct {
	listener net.Listener
	target   string
	mu       sync.Mutex
	down     bool
	conns    []net.Conn
}

func startProxy(t *testing.T, target string) *proxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	p := &proxy{listener: listener, target: target}
	t.Cleanup(func() { listener.Close(); p.setDown(true) })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			p.forward(client)
		}
	}()
	return p
}

func (p *proxy) forward(client net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	server, err := net.Dial("tcp", p.target)
	if p.down || err != nil {
		client.Close()
		if server != nil {
			server.Close()
		}
		return
	}
	p.conns = append(p.conns, client, server)
	go func() { io.Copy(server, client); server.Close() }()
	go func() { io.Copy(client, server); client.Close() }()
}

func (p *proxy) setDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
	if down {
		for _, c := range p.conns {
			c.Close()
		}
		p.conns = nil
	}
}

// recovered polls until the store can reach Valkey again.
func recovered(t *testing.T, s *Store) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		if _, err := s.Maintain(ctx); err == nil {
			return
		}
		select {
		case <-deadline:
			t.Fatal("no recovery")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestOutageAndRecovery(t *testing.T) {
	p := startProxy(t, config(t).Address)
	s := newStore(t, func(c *Config) { c.Address = p.listener.Addr().String() })
	r, lease := register(t, s)

	p.setDown(true)
	_, err := s.List(ctx, svc)
	wantErr(t, err, ErrUnavailable)
	_, err = s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	wantErr(t, err, ErrUnavailable)
	wantErr(t, s.Check(ctx), ErrUnavailable)

	p.setDown(false)
	recovered(t, s)
	_, err = s.Heartbeat(ctx, alice, r.InstanceID, lease.ID, registry.StatusReady)
	must(t, err)
}

// TestValkeyRestart runs only when TOMATO_TEST_VALKEY_RESTART holds a command
// that restarts the test Valkey, for example "docker compose restart valkey".
func TestValkeyRestart(t *testing.T) {
	command := strings.Fields(os.Getenv("TOMATO_TEST_VALKEY_RESTART"))
	if len(command) == 0 {
		t.Skip("TOMATO_TEST_VALKEY_RESTART is not set")
	}
	s := newStore(t)
	register(t, s)
	before := list(t, s)
	output, err := exec.Command(command[0], command[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("restart: %v: %s", err, output)
	}
	recovered(t, s)
	_, err = s.List(ctx, svc)
	wantErr(t, err, ErrWarming)
	endWarmup(t, s)
	if list(t, s).Epoch == before.Epoch {
		t.Fatal("epoch survived a restart")
	}
}
