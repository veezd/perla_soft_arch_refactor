package shell

import (
	"sync"
	"testing"
	"time"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// statusCore to rdzen z rola core.StatusSource; stan zmienia test z innej goroutyny niz petla.
type statusCore struct {
	mu     sync.Mutex
	state  healthGrpc.HealthState
	reason string
}

func (c *statusCore) Name() string { return "statusy" }

func (c *statusCore) Status() (healthGrpc.HealthState, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.reason
}

func (c *statusCore) set(s healthGrpc.HealthState, reason string) {
	c.mu.Lock()
	c.state, c.reason = s, reason
	c.mu.Unlock()
}

// Rdzen z core.StatusSource wplywa na stan uslugi: wygrywa najgorszy stan (FAILED > DEGRADED > OK),
// a powrot rdzenia do OK przywraca OK uslugi (bridge jest polaczony, brak ID = brak oczekiwanych ramek).
func TestStatusSourceWorstStateWins(t *testing.T) {
	sc := &statusCore{state: healthGrpc.HealthState_HEALTH_STATE_FAILED, reason: "no odometer state, import required"}
	h := startService(t, Config{}, sc)

	want := func(state healthGrpc.HealthState, reason string) {
		t.Helper()
		waitFor(t, 5*time.Second, "state "+state.String()+" "+reason, func() bool {
			s, r := h.rep.current()
			return s == state && r == reason
		})
	}
	want(healthGrpc.HealthState_HEALTH_STATE_FAILED, "no odometer state, import required")

	sc.set(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, "persist failed")
	want(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, "persist failed")

	sc.set(healthGrpc.HealthState_HEALTH_STATE_OK, "")
	want(healthGrpc.HealthState_HEALTH_STATE_OK, "")
}

// Wlasny problem uslugi (brak polaczenia z can-bridge) i problem rdzenia lacza sie w jeden powod,
// a stan to gorszy z nich.
func TestStatusSourceCombinesWithServiceReasons(t *testing.T) {
	cfg := &Config{}
	sc := &statusCore{state: healthGrpc.HealthState_HEALTH_STATE_DEGRADED, reason: "persist failed"}
	svc, err := New(cfg, nil, NewEnv(cfg), Options{Reporter: newRecReporter()})
	if err != nil {
		t.Fatal(err)
	}
	svc.statusSources = append(svc.statusSources, sc)
	rep := svc.rep.(*recReporter)

	svc.evaluate() // bridge niepolaczony: DEGRADED + DEGRADED rdzenia
	if s, r := rep.current(); s != healthGrpc.HealthState_HEALTH_STATE_DEGRADED || r != reasonBridgeDown+"; persist failed" {
		t.Errorf("state = %v %q", s, r)
	}
	sc.set(healthGrpc.HealthState_HEALTH_STATE_FAILED, "odometer state corrupted")
	svc.evaluate()
	if s, r := rep.current(); s != healthGrpc.HealthState_HEALTH_STATE_FAILED || r != reasonBridgeDown+"; odometer state corrupted" {
		t.Errorf("state = %v %q", s, r)
	}
}
