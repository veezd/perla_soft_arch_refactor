package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Przez tyle czasu od wyrzucenia paczki z pelnej kolejki usluga jest DEGRADED.
const dropDegradedFor = 60 * time.Second

// Powody DEGRADED sa stale, inaczej kazda zmiana tekstu wymuszalaby natychmiastowa wysylke
// do health-monitor.
const (
	reasonBridgeDown = "can-bridge disconnected"
	reasonMQTTDown   = "MQTT broker disconnected"
	reasonDropped    = "batches dropped in the last 60 s"
)

// uplink zbiera ramki z can-bridge w paczki, kolejkuje je dla publishera i raportuje stan.
// Pola pending i metoda loop nalezą do jednej goroutine.
type uplink struct {
	queue    *batchQueue
	clk      clock.Clock
	setState func(healthGrpc.HealthState, string)
	mqttUp   func() bool

	frames  chan *canGrpc.Frame
	pending []update
	hb      sdnotify.Progress

	bridgeUp atomic.Bool
	lastDrop atomic.Int64 // Mono() ostatniego wyrzucenia paczki, 0 = nigdy

	framesIn, batchesDropped *status.Counter
	queueBatches             *status.Gauge
}

func newUplink(queue *batchQueue, clk clock.Clock, rep *status.Reporter, setState func(healthGrpc.HealthState, string),
	mqttUp func() bool, frameQueue int) *uplink {
	return &uplink{
		queue:          queue,
		clk:            clk,
		setState:       setState,
		mqttUp:         mqttUp,
		frames:         make(chan *canGrpc.Frame, frameQueue),
		framesIn:       rep.Counter("frames_in"),
		batchesDropped: rep.Counter("batches_dropped"),
		queueBatches:   rep.Gauge("queue_batches"),
	}
}

// handler zwraca handler bridgeclient. Odpowiedz bez ramki jest pomijana. Gdy bufor jest
// pelny, czeka na petle glowna (ctx konczy czekanie): wolny odbior spowalnia strumien gRPC,
// a nadmiar gubi can-bridge i liczy jako dropped_slow_subscriber.
func (u *uplink) handler(ctx context.Context) func(*canGrpc.SubscribeResponse) {
	return func(resp *canGrpc.SubscribeResponse) {
		f := resp.GetFrame()
		if f == nil {
			return
		}
		u.framesIn.Add(1)
		select {
		case u.frames <- f:
		case <-ctx.Done():
		}
	}
}

func (u *uplink) onConnect() {
	u.bridgeUp.Store(true)
	u.evaluate()
}

func (u *uplink) onDisconnect() {
	u.bridgeUp.Store(false)
	u.evaluate()
}

// collect przenosi ramki z bufora do biezacej paczki bez czekania.
func (u *uplink) collect() {
	for {
		select {
		case f := <-u.frames:
			u.pending = append(u.pending, toUpdate(f, time.Now(), time.Local))
		default:
			return
		}
	}
}

// flush zamienia zebrane ramki w jedna paczke i wrzuca ja do kolejki.
func (u *uplink) flush() {
	if len(u.pending) == 0 {
		return // pusty interwal = brak publikacji
	}
	payload, err := json.Marshal(u.pending)
	if err != nil {
		// nie powinno sie zdarzyc, wartosci nieskonczone sa odfiltrowane w toUpdate
		slog.Error("encoding batch failed, batch dropped", "frames", len(u.pending), "err", err)
		u.noteDrop()
	} else if dropped := u.queue.push(payload, len(u.pending)); dropped > 0 {
		u.noteDrop()
		if dropped == 1 || dropped%dropLogEvery == 0 {
			slog.Warn("MQTT buffer full, dropping oldest batches", "dropped_total", dropped)
		}
	}
	u.pending = u.pending[:0]
}

func (u *uplink) noteDrop() {
	u.batchesDropped.Add(1)
	u.lastDrop.Store(u.clk.Mono())
}

// tick odswieza gauge kolejki i stan, wolane co send-interval.
func (u *uplink) tick() {
	u.queueBatches.Set(float64(u.queue.len()))
	u.evaluate()
}

// evaluate: OK, a DEGRADED, gdy bridge albo MQTT sa rozlaczone lub w ostatnich 60 s
// wyrzucono paczke.
func (u *uplink) evaluate() {
	var reasons []string
	if !u.bridgeUp.Load() {
		reasons = append(reasons, reasonBridgeDown)
	}
	if !u.mqttUp() {
		reasons = append(reasons, reasonMQTTDown)
	}
	if last := u.lastDrop.Load(); last != 0 && time.Duration(u.clk.Mono()-last) < dropDegradedFor {
		reasons = append(reasons, reasonDropped)
	}
	if len(reasons) == 0 {
		u.setState(healthGrpc.HealthState_HEALTH_STATE_OK, "")
		return
	}
	u.setState(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, strings.Join(reasons, "; "))
}

// loop zbiera ramki i co interval wysyla je jako paczke, az do anulowania ctx.
// Po anulowaniu ramki juz odebrane tez trafiaja do paczki.
func (u *uplink) loop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		u.hb.Beat()
		select {
		case f := <-u.frames:
			u.pending = append(u.pending, toUpdate(f, time.Now(), time.Local))
		case <-ticker.C:
			u.flush()
			u.tick()
		case <-ctx.Done():
			slog.Info("shutting down")
			u.collect()
			u.flush()
			u.tick()
			return
		}
	}
}
