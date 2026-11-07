package main

import (
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/battery"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/display"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/energy"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/speed"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/vehiclestatus"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// coreFactories to jedyne miejsce rejestracji rdzeni; kolejnosc na liscie to stala kolejnosc
// petli (rdzen dostaje wyjscia tylko wczesniejszych). Kazde zadanie 12-18 dopisuje jedna
// linie w tej kolejnosci:
//
//	speed.Factory,         // 12
//	battery.Factory,       // 14
//	odometer.Factory,      // 13
//	energy.Factory,        // 15
//	faults.Factory,        // 16
//	vehiclestatus.Factory, // 17
//	display.Factory,       // 18
//
// Wyswietlacz jest ostatni, bo sklada stan ze wszystkich wczesniejszych rdzeni (dostaje ich
// wyjscia przez core.*Consumer).
var coreFactories = []shell.CoreFactory{
	speed.Factory,         // 12
	battery.Factory,       // 14
	odometerFactory,       // 13 (odometer_factory.go: reads and writes odometer.json, so it lives in package main)
	energy.Factory,        // 15
	faultsFactory,         // 16 (faults_factory.go: reads errors.csv, so it lives in package main)
	vehiclestatus.Factory, // 17
	display.Factory,       // 18 (last: consumes every other core's output)
}
