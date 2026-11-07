package shell

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	// frameBuffer to pojemnosc kolejki ramek miedzy odbiorem z gRPC a petla (G9), przy ~1000
	// ramek/s kilka sekund zapasu. Po przepelnieniu ginie najstarsza ramka (dropped_frames).
	frameBuffer = 4096
	// healthBuffer: SystemHealth przychodzi ~1/s, wiec wystarczy kilka; najstarszy ginie.
	healthBuffer = 8

	healthMinBackoff = 500 * time.Millisecond
	healthMaxBackoff = 10 * time.Second
	// Strumien dzialajacy co najmniej tak dlugo uznajemy za zdrowy i zerujemy backoff.
	healthHealthyStream = 30 * time.Second
)

// dropQueue to ograniczona kolejka z polityka "gubi najstarszy": push nigdy nie blokuje,
// a gdy kolejka jest pelna, usuwa najstarszy element i liczy go w dropped (moze byc nil).
// Jeden producent (push) i jeden konsument (ch).
type dropQueue[T any] struct {
	ch      chan T
	dropped *status.Counter
}

func newDropQueue[T any](size int, dropped *status.Counter) *dropQueue[T] {
	return &dropQueue[T]{ch: make(chan T, size), dropped: dropped}
}

func (q *dropQueue[T]) push(v T) {
	for {
		select {
		case q.ch <- v:
			return
		default:
		}
		// pelna: zwalniamy miejsce kosztem najstarszego (konsument mogl je zabrac pierwszy)
		select {
		case <-q.ch:
			if q.dropped != nil {
				q.dropped.Add(1)
			}
		default:
		}
	}
}

// inputs to wynik rozwiazania nazw ramek z rdzeni na ID z DBC.
type inputs struct {
	// ids to posortowana, bez powtorzen suma ID ramek rdzeni i ramek usterek: tyle subskrybujemy.
	ids []uint32
	// perCore[i] to ID ramek rdzenia i (z Frames()); nil dla rdzeni bez FrameCore.
	perCore []map[uint32]struct{}
	// faultIDs to ID ramek o nazwie konczacej sie sufiksem usterek.
	faultIDs map[uint32]struct{}
}

// resolveInputs zamienia nazwy z Frames() na ID przez candb i dolacza ID ramek usterek.
// Nieznane nazwy daja blad konfiguracji z lista wszystkich naraz (start konczy sie kodem 2).
func resolveInputs(cores []core.Core, faultSuffixes []string) (*inputs, error) {
	in := &inputs{perCore: make([]map[uint32]struct{}, len(cores)), faultIDs: make(map[uint32]struct{})}
	all := make(map[uint32]struct{})
	var unknown []string
	for i, c := range cores {
		fc, ok := c.(core.FrameCore)
		if !ok {
			continue
		}
		set := make(map[uint32]struct{})
		for _, name := range fc.Frames() {
			id, ok := candb.IDByName(name)
			if !ok {
				u := fmt.Sprintf("%q (core %s)", name, c.Name())
				if !slices.Contains(unknown, u) {
					unknown = append(unknown, u)
				}
				continue
			}
			set[id] = struct{}{}
			all[id] = struct{}{}
		}
		in.perCore[i] = set
	}
	if len(unknown) > 0 {
		return nil, configErrorf("unknown CAN frame name(s) not in the DBC: %s", strings.Join(unknown, ", "))
	}
	for _, id := range candb.IDsWithSuffix(faultSuffixes...) {
		in.faultIDs[id] = struct{}{}
		all[id] = struct{}{}
	}
	for id := range all {
		in.ids = append(in.ids, id)
	}
	sort.Slice(in.ids, func(a, b int) bool { return in.ids[a] < in.ids[b] })
	return in, nil
}

// watchHealth utrzymuje strumien HealthService.Watch i przekazuje kazdy SystemHealth do handle
// (wolane sekwencyjnie). Po zerwaniu laczy sie ponownie bez konca, z backoffem 0,5 s -> 10 s
// (x2), zerowanym po strumieniu zdrowym przez 30 s. Wraca nil po anulowaniu ctx; blad tylko
// przy blednym adresie. Niedostepny health-monitor nie jest bledem usluge: rdzen wyswietlacza
// sam ocenia wiek ostatniego SystemHealth.
func watchHealth(ctx context.Context, addr string, handle func(*healthGrpc.SystemHealth), dial ...grpc.DialOption) error {
	opts := append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, dial...)
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return fmt.Errorf("grpc client for %s: %w", addr, err)
	}
	defer conn.Close()
	client := healthGrpc.NewHealthServiceClient(conn)

	backoff := healthMinBackoff
	failures := 0
	for {
		started := time.Now()
		n, err := watchOnce(ctx, client, handle)
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(started) >= healthHealthyStream {
			backoff, failures = healthMinBackoff, 0
		}
		failures++
		// przy dlugiej niedostepnosci health-monitor co ~5 min jedno ostrzezenie
		if failures == 1 || failures%30 == 0 {
			slog.Warn("health-monitor watch ended, reconnecting", "addr", addr, "err", err, "updates", n, "attempt", failures, "retry_in", backoff)
		} else {
			slog.Debug("health-monitor still unavailable", "err", err, "attempt", failures)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, healthMaxBackoff)
	}
}

// watchOnce prowadzi jeden strumien Watch, zwraca liczbe odebranych SystemHealth i blad konca.
func watchOnce(ctx context.Context, client healthGrpc.HealthServiceClient, handle func(*healthGrpc.SystemHealth)) (int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := client.Watch(ctx, &healthGrpc.WatchRequest{})
	if err != nil {
		return 0, err
	}
	slog.Info("watching health-monitor")
	n := 0
	for {
		h, err := s.Recv()
		if err != nil {
			return n, err
		}
		handle(h)
		n++
	}
}
