package sdnotify

import "sync/atomic"

// Progress to gotowa funkcja alive dla Watchdog: glowna petla uslugi woła Beat przy kazdej
// iteracji, a Alive mowi, czy od poprzedniego pytania nastapil postep. Bezpieczny dla
// wielu goroutyn, Alive wolac tylko z jednej (Watchdog). Uzycie:
//
//	var hb sdnotify.Progress
//	go sdnotify.Watchdog(ctx, hb.Alive)
type Progress struct {
	beats atomic.Uint64
	seen  atomic.Uint64
}

// Beat zapisuje iteracje petli.
func (p *Progress) Beat() { p.beats.Add(1) }

// Alive zwraca true, gdy byl Beat od poprzedniego wywolania Alive.
func (p *Progress) Alive() bool {
	cur := p.beats.Load()
	return cur != p.seen.Swap(cur)
}
