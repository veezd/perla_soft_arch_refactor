package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Bufor miedzy odbiorem z gRPC a zapisem. Przy ~800 ramkach/s to kilka sekund zapasu
// na chwilowo wolny dysk. Gdy sie zapelni, nowe ramki sa odrzucane i liczone w dropped_queue
// (odbior z gRPC nigdy nie czeka na dysk).
const frameBuffer = 4096

const bridgeDownReason = "can-bridge disconnected"

// logger laczy kolejke ramek z bridgeclient, zapis plikow i raportowanie stanu.
type logger struct {
	cfg          config
	raw, signals *rotatingCSV
	logs         []*rotatingCSV

	frames   chan *canGrpc.Frame
	setState func(healthGrpc.HealthState, string)
	hb       sdnotify.Progress

	framesIn, rowsRaw, rowsSignals, fsyncs, rotations, droppedQueue *status.Counter
	queueDepth                                                      *status.Gauge
}

func newLogger(cfg config, rep *status.Reporter, setState func(healthGrpc.HealthState, string), queue int) *logger {
	maxSize := cfg.rotateSizeMB << 20
	l := &logger{
		cfg:          cfg,
		raw:          newRotatingCSV(cfg.dir, datafiles.Raw, cfg.rotateInterval, maxSize),
		signals:      newRotatingCSV(cfg.dir, datafiles.Signals, cfg.rotateInterval, maxSize),
		frames:       make(chan *canGrpc.Frame, queue),
		setState:     setState,
		framesIn:     rep.Counter("frames_in"),
		rowsRaw:      rep.Counter("rows_raw"),
		rowsSignals:  rep.Counter("rows_signals"),
		fsyncs:       rep.Counter("fsyncs"),
		rotations:    rep.Counter("rotations"),
		droppedQueue: rep.Counter("dropped_queue"),
		queueDepth:   rep.Gauge("queue_depth"),
	}
	l.logs = []*rotatingCSV{l.raw, l.signals}
	for _, w := range l.logs {
		w.onSync = func() { l.fsyncs.Add(1) }
		w.onRotate = func() { l.rotations.Add(1) }
	}
	return l
}

// onResponse to handler bridgeclient: odpowiedz bez ramki jest pomijana, a przy pelnej
// kolejce ramka jest odrzucana (nie blokujemy odbioru).
func (l *logger) onResponse(resp *canGrpc.SubscribeResponse) {
	f := resp.GetFrame()
	if f == nil {
		return
	}
	l.framesIn.Add(1)
	select {
	case l.frames <- f:
	default:
		if n := l.droppedQueue.Load(); n == 0 || (n+1)%1000 == 0 {
			slog.Warn("write queue full, dropping frame", "dropped_total", n+1, "queue", cap(l.frames))
		}
		l.droppedQueue.Add(1)
	}
	l.queueDepth.Set(float64(len(l.frames)))
}

func (l *logger) onConnect() { l.setState(healthGrpc.HealthState_HEALTH_STATE_OK, "") }

func (l *logger) onDisconnect() {
	l.setState(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, bridgeDownReason)
}

// loop zapisuje ramki z kolejki, robi fsync i rotacje az do anulowania ctx (zwraca nil,
// po zapisaniu ramek juz odebranych) albo bledu zapisu (ustawia wtedy stan FAILED).
// Przy kazdym wyjsciu domyka pliki, zeby nie zostawiac .part.
func (l *logger) loop(ctx context.Context) (err error) {
	defer func() {
		if err != nil {
			l.setState(healthGrpc.HealthState_HEALTH_STATE_FAILED, err.Error())
		}
		for _, w := range l.logs {
			if cerr := w.close(); cerr != nil {
				slog.Error("closing log file failed", "err", cerr)
			}
		}
	}()

	fsync := time.NewTicker(l.cfg.fsyncInterval)
	defer fsync.Stop()
	rotate := time.NewTicker(time.Second)
	defer rotate.Stop()

	var rec []string
	for {
		l.hb.Beat()
		select {
		case f := <-l.frames:
			l.queueDepth.Set(float64(len(l.frames)))
			if err := l.writeFrame(f, time.Now(), &rec); err != nil {
				return err
			}
		case <-fsync.C:
			for _, w := range l.logs {
				if err := w.sync(); err != nil {
					return err
				}
			}
		case now := <-rotate.C:
			for _, w := range l.logs {
				if err := w.rotateIfDue(now); err != nil {
					return err
				}
			}
		case <-ctx.Done():
			slog.Info("shutting down")
			// zapisujemy ramki juz odebrane, pliki domyka defer
			for {
				select {
				case f := <-l.frames:
					if err := l.writeFrame(f, time.Now(), &rec); err != nil {
						return err
					}
				default:
					l.queueDepth.Set(0)
					return nil
				}
			}
		}
	}
}

// writeFrame dopisuje ramke do logu raw i kazdy jej sygnal do logu signals, liczac wiersze.
// rec jest wielokrotnie uzywanym buforem rekordu (csv.Writer go nie zatrzymuje).
func (l *logger) writeFrame(f *canGrpc.Frame, now time.Time, rec *[]string) error {
	ts := now
	if f.GetTimestamp() != nil {
		ts = f.GetTimestamp().AsTime()
	}
	tsText := datafiles.FormatTime(ts)
	id := datafiles.FormatID(f.GetId())

	*rec = append((*rec)[:0], tsText, id, fmt.Sprintf("%X", f.GetRawData()))
	if err := l.raw.write(now, *rec); err != nil {
		return err
	}
	l.rowsRaw.Add(1)
	for _, s := range f.GetSignals() {
		*rec = append((*rec)[:0], tsText, id, f.GetName(), s.GetName(),
			strconv.FormatFloat(s.GetValue(), 'g', -1, 64), s.GetUnit(), s.GetLabel())
		if err := l.signals.write(now, *rec); err != nil {
			return err
		}
		l.rowsSignals.Add(1)
	}
	return nil
}
