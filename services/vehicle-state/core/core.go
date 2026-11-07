// Package core definiuje kontrakt rdzeni domenowych vehicle-state (docs/architecture.md par. 6,
// ADR 0003). Rdzen jest czysty (G8): dostaje wejscie i "teraz" (czas monotoniczny), zwraca
// wyjscia. Zadnej sieci, dysku, goroutyn ani time.Now() wewnatrz rdzenia.
//
// Rdzen to dowolny typ z metoda Name(), ktory implementuje wybrane z ponizszych interfejsow.
// Powloka (shell) sprawdza je asercja typu przy starcie, wiec rdzen implementuje tylko to,
// czego potrzebuje:
//
//   - FrameCore: dostaje ramki CAN, ktorych nazwy zwraca Frames(),
//   - TickCore: dostaje tick co 25 ms,
//   - *Consumer: dostaje wyjscia wczesniejszych rdzeni (wejscia pochodne),
//   - HealthConsumer: dostaje SystemHealth z health-monitor,
//   - Shutdowner: jest wolany raz przy zamykaniu uslugi (np. flush przebiegu),
//   - StatsSource: udostepnia narastajace liczniki; powloka publikuje je w perlakit/status
//     jako <Name()>_<klucz> (np. speed_bad_frames).
//   - StatusSource: zglasza powloce wlasny stan zdrowia (np. odometr: brak pliku z przebiegiem).
//
// Kolejnosc rdzeni jest stala i okresla ja jedno miejsce rejestracji (cores.go w pakiecie main):
// speed, battery, odometer, energy, faults, vehiclestatus, display. Wyjscie rdzenia trafia do
// kazdego POZNIEJSZEGO rdzenia, ktory implementuje odpowiedni *Consumer, a wyjscia tamtego
// rdzenia dalej w dol tej samej kolejnosci. Wszystko dzieje sie synchronicznie w jednej
// goroutynie petli.
//
// Wyjscie jest niemutowalne po zwroceniu z rdzenia: petla dopisuje do niego naglowek, publikuje
// je subskrybentom gRPC i przekazuje dalszym rdzeniom, wiec rdzen nie moze zachowac wskaznika
// i go potem zmieniac. Rdzen wypelnia w Header tylko source_*; service, seq i published_*
// ustawia petla w jednym miejscu tuz przed publikacja.
package core

import (
	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	faultsGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/faults/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"
)

// Output to jedna zmiana stanu do opublikowania; dokladnie jedno pole oneof value musi byc
// ustawione i niepuste.
type Output = *stateGrpc.StateUpdate

// Core to wspolny mianownik rdzeni: nazwa do logow i komunikatow o bledach konfiguracji.
type Core interface {
	Name() string
}

// FrameCore dostaje ramki CAN. Frames zwraca nazwy ramek z DBC (zwykle z flag rdzenia);
// powloka zamienia je na ID przez candb i konczy start kodem 2, gdy ktoras nazwa nie istnieje.
// Frames jest wolane raz, przy starcie. nowMono to Clock.Mono() w chwili obslugi zdarzenia,
// wiek ramki rdzen liczy z f.ReceivedMonoNs.
type FrameCore interface {
	Frames() []string
	OnFrame(f *canGrpc.Frame, nowMono int64) []Output
}

// FaultFrameCore to opcjonalny znacznik rdzenia ramek, ktory dostaje takze kazda ramke
// z flagi -faults-suffixes (domyslnie *_NODE i *_EMCY), niezaleznie od Frames().
// Uzywa go rdzen usterek (zadanie 16).
type FaultFrameCore interface {
	FrameCore
	WantsFaultFrames()
}

// TickCore dostaje tick co 25 ms (rdzenie maja wlasne okresy publikacji i je odmierzaja
// z nowMono).
type TickCore interface {
	OnTick(nowMono int64) []Output
}

// Wejscia pochodne: wyjscie jednego rdzenia jako wejscie pozniejszych. Rdzen implementuje
// tylko te, ktorych potrzebuje (np. odometr: OnSpeed, energia: OnBattery i OnOdometer,
// wyswietlacz: wszystkie).

type SpeedConsumer interface {
	OnSpeed(s *vehicleGrpc.Speed, nowMono int64) []Output
}

type OdometerConsumer interface {
	OnOdometer(o *vehicleGrpc.Odometer, nowMono int64) []Output
}

type BatteryConsumer interface {
	OnBattery(b *batteryGrpc.BatteryPack, nowMono int64) []Output
}

type EnergyConsumer interface {
	OnEnergy(e *batteryGrpc.EnergyWindow, nowMono int64) []Output
}

type FaultsConsumer interface {
	OnFaults(a *faultsGrpc.ActiveFaults, nowMono int64) []Output
}

type VehicleStatusConsumer interface {
	OnVehicleStatus(v *vehicleGrpc.VehicleStatus, nowMono int64) []Output
}

// HealthConsumer dostaje kazdy SystemHealth z health-monitor (HealthService.Watch). Gdy
// health-monitor jest niedostepny, nie wola sie go wcale: rdzen ocenia to po wieku
// ostatniego SystemHealth (Env nie niesie zdarzenia "brak health").
type HealthConsumer interface {
	OnHealth(h *healthGrpc.SystemHealth, nowMono int64) []Output
}

// Shutdowner jest wolany raz przy zamykaniu uslugi (SIGTERM), po ostatnim zdarzeniu petli
// i przed wyjsciem procesu. Potrzebny odometrowi do zapisu przebiegu (wolno blokowac:
// unit daje TimeoutStopSec=10).
type Shutdowner interface {
	Shutdown()
}

// StatsSource to opcjonalna rola rdzenia: liczniki diagnostyczne. Stats zwraca wartosci
// SKUMULOWANE od startu (klucz = nazwa licznika snake_case, wartosc tylko rosnie); powloka
// czyta je przy starcie i mniej wiecej raz na sekunde z goroutyny petli, wiec Stats nie
// potrzebuje blokad. Poziomy (np. liczba aktywnych usterek) nie sa licznikami i nie nadaja
// sie do Stats. Nowe klucze moga pojawiac sie w trakcie dzialania.
type StatsSource interface {
	Stats() map[string]uint64
}

// StatusSource to opcjonalna rola rdzenia, ktory moze byc w gorszym stanie niz reszta uslugi
// (np. odometr bez wiarygodnego pliku z przebiegiem: FAILED, blad zapisu: DEGRADED). Powloka
// przy kazdej ocenie statusu pyta wszystkie takie rdzenie i bierze NAJGORSZY stan (OK <
// DEGRADED < FAILED); powody niezdrowych rdzeni dopisuje do powodu uslugi. Rdzen zwraca
// HEALTH_STATE_OK i pusty powod, gdy nie ma uwag; powod ma byc staly (kazda zmiana tekstu
// wymusza natychmiastowa wysylke do health-monitor).
//
// Uwaga: ocena statusu jest wolana tez spoza goroutyny petli (hooki can-bridge), wiec Status
// MUSI byc bezpieczne dla wielu goroutyn (np. atomic albo mutex) i nie moze dotykac stanu rdzenia.
type StatusSource interface {
	Status() (state healthGrpc.HealthState, reason string)
}

// Env to wspolny, tylko do odczytu widok powloki, przekazywany rdzeniowi przy konstrukcji
// (CoreBuilder). Wolany wylacznie z goroutyny petli, wiec rdzenie nie potrzebuja blokad.
type Env interface {
	// LastFrameMono zwraca received_mono_ns (CLOCK_MONOTONIC, ns) najnowszej ramki CAN
	// przetworzonej przez petle, 0 gdy zadnej jeszcze nie bylo. Rdzen wyswietlacza uzywa go
	// jako zapasowego data_link_ok, gdy health-monitor nie odpowiada: wiek = nowMono - LastFrameMono.
	LastFrameMono() int64
	// FaultSuffixes zwraca sufiksy nazw ramek usterek z flagi -faults-suffixes (np. _NODE, _EMCY).
	FaultSuffixes() []string
	// StateDir zwraca katalog stanu z flagi -state-dir (przebieg: <StateDir>/odometer.json).
	StateDir() string
}
