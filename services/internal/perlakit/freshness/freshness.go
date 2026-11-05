// Package freshness ocenia wiek danych na podstawie czasu monotonicznego ramki zrodlowej.
package freshness

import (
	"time"

	common "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
)

// Of zwraca MISSING gdy sourceMonoNs == 0 (brak danych), FRESH gdy wiek <= staleAfter,
// inaczej STALE. Ujemny wiek (zrodlo "z przyszlosci", np. ramki z cache o czasie
// nowszym od odczytu zegara) traktujemy jako FRESH.
func Of(sourceMonoNs, nowMonoNs int64, staleAfter time.Duration) common.Freshness {
	if sourceMonoNs == 0 {
		return common.Freshness_FRESHNESS_MISSING
	}
	if nowMonoNs-sourceMonoNs <= int64(staleAfter) {
		return common.Freshness_FRESHNESS_FRESH
	}
	return common.Freshness_FRESHNESS_STALE
}
