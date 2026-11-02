package main

import (
	"encoding/hex"
	"fmt"
	"strconv"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
)

// Wiersze plikow Parquet. Timestamp to mikrosekundy od epoki, TIMESTAMP(MICROS, UTC).
// Teksty z malym zbiorem wartosci sa kodowane slownikowo.

type rawRow struct {
	Timestamp int64  `parquet:"timestamp,timestamp(microsecond)"`
	ID        uint32 `parquet:"id"`
	Data      []byte `parquet:"data"`
}

type signalRow struct {
	Timestamp  int64   `parquet:"timestamp,timestamp(microsecond)"`
	FrameID    uint32  `parquet:"frame_id"`
	FrameName  string  `parquet:"frame_name,dict"`
	SignalName string  `parquet:"signal_name,dict"`
	Value      float64 `parquet:"value"`
	Unit       string  `parquet:"unit,dict"`
	Label      string  `parquet:"label,dict"`
}

// rowFormat opisuje konwersje jednego rodzaju logu CSV do Parquet.
type rowFormat[T any] struct {
	kind  datafiles.Kind
	parse func(rec []string) (row T, tsMicros int64, err error)
}

var rawFormat = rowFormat[rawRow]{
	kind: datafiles.Raw,
	parse: func(rec []string) (rawRow, int64, error) {
		ts, err := datafiles.ParseTime(rec[0])
		if err != nil {
			return rawRow{}, 0, fmt.Errorf("timestamp: %w", err)
		}
		id, err := datafiles.ParseID(rec[1])
		if err != nil {
			return rawRow{}, 0, fmt.Errorf("id: %w", err)
		}
		data, err := hex.DecodeString(rec[2])
		if err != nil {
			return rawRow{}, 0, fmt.Errorf("data: %w", err)
		}
		return rawRow{Timestamp: ts.UnixMicro(), ID: id, Data: data}, ts.UnixMicro(), nil
	},
}

var signalFormat = rowFormat[signalRow]{
	kind: datafiles.Signals,
	parse: func(rec []string) (signalRow, int64, error) {
		ts, err := datafiles.ParseTime(rec[0])
		if err != nil {
			return signalRow{}, 0, fmt.Errorf("timestamp: %w", err)
		}
		id, err := datafiles.ParseID(rec[1])
		if err != nil {
			return signalRow{}, 0, fmt.Errorf("frame_id: %w", err)
		}
		value, err := strconv.ParseFloat(rec[4], 64)
		if err != nil {
			return signalRow{}, 0, fmt.Errorf("value: %w", err)
		}
		return signalRow{
			Timestamp:  ts.UnixMicro(),
			FrameID:    id,
			FrameName:  rec[2],
			SignalName: rec[3],
			Value:      value,
			Unit:       rec[5],
			Label:      rec[6],
		}, ts.UnixMicro(), nil
	},
}
