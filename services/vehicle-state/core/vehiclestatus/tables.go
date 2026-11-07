package vehiclestatus

import (
	"math"

	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"
)

// Tabele mapowania wartosci CAN na enumy semantyczne. Kazda odpowiada tabeli VAL_ z DBC
// (can-db/CAN_DB.dbc); test zgodnosci (dbc_test.go) porownuje je z candb.ValueTable, wiec zmiana
// VAL_ bez zmiany tych tabel wywala test. Wartosc spoza tabeli to *_UNKNOWN (licznik unknown_value).
// Mapowanie jest po wartosci liczbowej, Signal.label z mostka sluzy tylko do logow.

// gearTable: VAL_ 993 PRND 0 "P" 1 "R" 2 "N" 3 "D".
var gearTable = map[int64]vehicleGrpc.Gear{
	0: vehicleGrpc.Gear_GEAR_P,
	1: vehicleGrpc.Gear_GEAR_R,
	2: vehicleGrpc.Gear_GEAR_N,
	3: vehicleGrpc.Gear_GEAR_D,
}

// headlightsTable: VAL_ 994 Headlights 0 "OFF" 1 "AUTO" 2 "DAY" 3 "NIGHT" 4 "HIGHBEAMS".
var headlightsTable = map[int64]vehicleGrpc.Headlights{
	0: vehicleGrpc.Headlights_HEADLIGHTS_OFF,
	1: vehicleGrpc.Headlights_HEADLIGHTS_AUTO,
	2: vehicleGrpc.Headlights_HEADLIGHTS_DAY,
	3: vehicleGrpc.Headlights_HEADLIGHTS_NIGHT,
	4: vehicleGrpc.Headlights_HEADLIGHTS_HIGH_BEAMS,
}

// turnSignalTable: VAL_ 994 TurnSignal_Left / TurnSignal_Right 0 "OFF" 1 "ONCE" 2 "ON".
var turnSignalTable = map[int64]vehicleGrpc.TurnSignal{
	0: vehicleGrpc.TurnSignal_TURN_SIGNAL_OFF,
	1: vehicleGrpc.TurnSignal_TURN_SIGNAL_ONCE,
	2: vehicleGrpc.TurnSignal_TURN_SIGNAL_ON,
}

// hazardTable: VAL_ 994 Emergency 0 "OFF" 1 "ON".
var hazardTable = map[int64]bool{
	0: false,
	1: true,
}

// lookup zwraca wpis tabeli dla wartosci sygnalu. Wartosc nieznana, niecalkowita, NaN albo
// poza zakresem int32 nie jest w tabeli (ok=false).
func lookup[T any](table map[int64]T, v float64) (T, bool) {
	if !(math.Abs(v) < 1<<31) || v != math.Trunc(v) { // NaN odpada na pierwszym porownaniu
		var zero T
		return zero, false
	}
	e, ok := table[int64(v)]
	return e, ok
}
