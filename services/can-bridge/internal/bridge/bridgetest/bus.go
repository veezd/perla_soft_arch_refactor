// Package bridgetest to adapter magistrali w pamieci dla bridge.Bus, do testow bez vcan0.
// Jak SocketCAN zwraca nadane ramki przez Receive jako Local (loopback).
package bridgetest

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"

	"go.einride.tech/can"
)

// queueSize to pojemnosc kolejki odbioru (wstrzykniete ramki i loopback Transmit).
const queueSize = 64

type item struct {
	r    canbus.Received
	idle bool
	done chan struct{} // nil = nikt nie czeka na obsluge (loopback)
}

// Bus jest bezpieczny dla wielu goroutine. Zerowa wartosc nie jest gotowa, uzywac New.
type Bus struct {
	in chan item

	mu          sync.Mutex
	transmitted []can.Frame
	txErr       error
	block       bool

	kernelDropped atomic.Uint64
}

func New() *Bus { return &Bus{in: make(chan item, queueSize)} }

// Receive obsluguje kolejke az do anulowania ctx (zwraca nil).
func (b *Bus) Receive(ctx context.Context, handle func(canbus.Received), onIdle func()) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case it := <-b.in:
			if it.idle {
				if onIdle != nil {
					onIdle()
				}
			} else {
				handle(it.r)
			}
			if it.done != nil {
				close(it.done)
			}
		}
	}
}

// Inject podaje ramke do Receive i blokuje, az handle sie zakonczy (ramka jest wtedy
// opublikowana). Receive musi dzialac, inaczej Inject blokuje na zawsze.
func (b *Bus) Inject(r canbus.Received) {
	done := make(chan struct{})
	b.in <- item{r: r, done: done}
	<-done
}

// Idle wywoluje onIdle w Receive (tick cichej magistrali) i blokuje do jego zakonczenia.
func (b *Bus) Idle() {
	done := make(chan struct{})
	b.in <- item{idle: true, done: done}
	<-done
}

// Transmit zapisuje ramke i kolejkuje ja z powrotem do Receive jako Local.
func (b *Bus) Transmit(ctx context.Context, f can.Frame) error {
	b.mu.Lock()
	block, err := b.block, b.txErr
	b.mu.Unlock()
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.transmitted = append(b.transmitted, f)
	b.mu.Unlock()
	select {
	case b.in <- item{r: canbus.Received{Frame: f, Wall: time.Now(), MonoNs: 1, Local: true}}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Transmitted zwraca kopie ramek zapisanych przez Transmit.
func (b *Bus) Transmitted() []can.Frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.transmitted)
}

// SetTransmitError sprawia, ze Transmit zwraca err (nil przywraca normalna prace).
func (b *Bus) SetTransmitError(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.txErr = err
}

// BlockTransmit sprawia, ze Transmit czeka na anulowanie ctx (np. pelna kolejka przy bus-off).
func (b *Bus) BlockTransmit(block bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.block = block
}

func (b *Bus) KernelDropped() uint64 { return b.kernelDropped.Load() }

func (b *Bus) SetKernelDropped(n uint64) { b.kernelDropped.Store(n) }
