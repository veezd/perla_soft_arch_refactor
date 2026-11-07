package shell

import (
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// deliver przekazuje wyjscie o do rdzenia c jako wejscie pochodne: type switch po wartosci
// oneof i wywolanie OnSpeed/OnOdometer/OnBattery/OnEnergy/OnFaults/OnVehicleStatus, jesli rdzen
// je implementuje. Zwraca wyjscia rdzenia albo nil (rdzen nie konsumuje tego rodzaju).
// Zdarzenia usterek (FAULT_EVENT) i stan wyswietlacza nie maja konsumentow w rdzeniach.
func deliver(c core.Core, o core.Output, nowMono int64) []core.Output {
	switch v := o.GetValue().(type) {
	case *stateGrpc.StateUpdate_Speed:
		if k, ok := c.(core.SpeedConsumer); ok {
			return k.OnSpeed(v.Speed, nowMono)
		}
	case *stateGrpc.StateUpdate_Odometer:
		if k, ok := c.(core.OdometerConsumer); ok {
			return k.OnOdometer(v.Odometer, nowMono)
		}
	case *stateGrpc.StateUpdate_Battery:
		if k, ok := c.(core.BatteryConsumer); ok {
			return k.OnBattery(v.Battery, nowMono)
		}
	case *stateGrpc.StateUpdate_Energy:
		if k, ok := c.(core.EnergyConsumer); ok {
			return k.OnEnergy(v.Energy, nowMono)
		}
	case *stateGrpc.StateUpdate_FaultsActive:
		if k, ok := c.(core.FaultsConsumer); ok {
			return k.OnFaults(v.FaultsActive, nowMono)
		}
	case *stateGrpc.StateUpdate_VehicleStatus:
		if k, ok := c.(core.VehicleStatusConsumer); ok {
			return k.OnVehicleStatus(v.VehicleStatus, nowMono)
		}
	}
	return nil
}

// header zwraca rodzaj wyjscia i wskaznik na jego Header (tworzy pusty, gdy rdzen go nie
// ustawil). ok=false, gdy wyjscie jest puste albo nie ma ustawionej wartosci.
func header(o core.Output) (kind stateGrpc.Kind, h *commonGrpc.Header, ok bool) {
	// ensure ustawia naglowek wiadomosci, jesli go brak
	ensure := func(p **commonGrpc.Header) *commonGrpc.Header {
		if *p == nil {
			*p = &commonGrpc.Header{}
		}
		return *p
	}
	switch v := o.GetValue().(type) {
	case *stateGrpc.StateUpdate_Speed:
		if v.Speed != nil {
			return stateGrpc.Kind_KIND_SPEED, ensure(&v.Speed.Header), true
		}
	case *stateGrpc.StateUpdate_Odometer:
		if v.Odometer != nil {
			return stateGrpc.Kind_KIND_ODOMETER, ensure(&v.Odometer.Header), true
		}
	case *stateGrpc.StateUpdate_Battery:
		if v.Battery != nil {
			return stateGrpc.Kind_KIND_BATTERY, ensure(&v.Battery.Header), true
		}
	case *stateGrpc.StateUpdate_Energy:
		if v.Energy != nil {
			return stateGrpc.Kind_KIND_ENERGY, ensure(&v.Energy.Header), true
		}
	case *stateGrpc.StateUpdate_FaultsActive:
		if v.FaultsActive != nil {
			return stateGrpc.Kind_KIND_FAULTS_ACTIVE, ensure(&v.FaultsActive.Header), true
		}
	case *stateGrpc.StateUpdate_FaultEvent:
		if v.FaultEvent != nil {
			return stateGrpc.Kind_KIND_FAULT_EVENT, ensure(&v.FaultEvent.Header), true
		}
	case *stateGrpc.StateUpdate_VehicleStatus:
		if v.VehicleStatus != nil {
			return stateGrpc.Kind_KIND_VEHICLE_STATUS, ensure(&v.VehicleStatus.Header), true
		}
	case *stateGrpc.StateUpdate_Display:
		if v.Display != nil {
			return stateGrpc.Kind_KIND_DISPLAY, ensure(&v.Display.Header), true
		}
	}
	return stateGrpc.Kind_KIND_UNSPECIFIED, nil, false
}
