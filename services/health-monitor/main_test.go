package main

import (
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // testy nie smieca ostrzezeniami sysinfo
	os.Exit(m.Run())
}

func TestParseOptionsDefaults(t *testing.T) {
	o, err := parseOptions(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.addr != "localhost:50053" || o.canIface != "vcan0" || o.dataDir != "/var/lib/perla" || o.minYear != 2026 || o.logLevel != "info" {
		t.Errorf("defaults = %+v", o)
	}
	c := o.cfg
	if !slices.Equal(c.Critical, []string{"can-bridge", "vehicle-state"}) ||
		!slices.Equal(c.Normal, []string{"data-logger", "telemetry-uplink"}) ||
		len(c.Periodic) != 1 || c.Periodic["data-archiver"] != 4*time.Hour ||
		c.HeartbeatTimeout != 3*time.Second || c.CPUTempWarnC != 80 || c.DiskFreeWarnPct != 10 {
		t.Errorf("config defaults = %+v", c)
	}
}

func TestParseOptionsOverrides(t *testing.T) {
	o, err := parseOptions([]string{
		"-addr", "localhost:1", "-critical", "a, b", "-normal", "", "-periodic", "job=30m, other=1h",
		"-heartbeat-timeout", "5s", "-can-iface", "can0", "-data-dir", "/x", "-cpu-temp-warn-c", "70",
		"-disk-free-warn-pct", "15", "-min-plausible-year", "2030", "-log-level", "debug",
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	c := o.cfg
	if !slices.Equal(c.Critical, []string{"a", "b"}) || len(c.Normal) != 0 ||
		c.Periodic["job"] != 30*time.Minute || c.Periodic["other"] != time.Hour ||
		c.HeartbeatTimeout != 5*time.Second || c.CPUTempWarnC != 70 || c.DiskFreeWarnPct != 15 ||
		o.addr != "localhost:1" || o.canIface != "can0" || o.dataDir != "/x" || o.minYear != 2030 || o.logLevel != "debug" {
		t.Errorf("parsed = %+v", o)
	}
}

// Niepoprawna konfiguracja: blad z jasnym komunikatem (main konczy z kodem 2, ADR 0008).
func TestParseOptionsRejectsInvalid(t *testing.T) {
	tests := map[string][]string{
		"periodic without period":    {"-periodic", "data-archiver"},
		"periodic bad duration":      {"-periodic", "data-archiver=soon"},
		"periodic zero period":       {"-periodic", "data-archiver=0s"},
		"periodic empty name":        {"-periodic", "=4h"},
		"periodic repeated":          {"-periodic", "a=1h,a=2h"},
		"periodic also critical":     {"-periodic", "can-bridge=4h"},
		"periodic also normal":       {"-periodic", "data-logger=4h"},
		"service in both lists":      {"-critical", "a,b", "-normal", "b,c"},
		"duplicate in a list":        {"-critical", "a,a"},
		"empty name in a list":       {"-critical", "a,,b"},
		"heartbeat timeout zero":     {"-heartbeat-timeout", "0s"},
		"heartbeat timeout negative": {"-heartbeat-timeout", "-1s"},
		"disk threshold above 100":   {"-disk-free-warn-pct", "101"},
		"disk threshold negative":    {"-disk-free-warn-pct", "-1"},
		"cpu threshold zero":         {"-cpu-temp-warn-c", "0"},
		"year too small":             {"-min-plausible-year", "1969"},
		"empty addr":                 {"-addr", ""},
		"empty can iface":            {"-can-iface", ""},
		"empty data dir":             {"-data-dir", ""},
		"unknown flag":               {"-bogus"},
		"positional argument":        {"extra"},
		"invalid log level":          {"-log-level", "loud"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseOptions(args, io.Discard); err == nil {
				t.Errorf("parseOptions(%v) succeeded, want an error", args)
			}
		})
	}
}

func TestParseOptionsHelpIsNotAnError(t *testing.T) {
	if _, err := parseOptions([]string{"-h"}, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("err = %v, want flag.ErrHelp", err)
	}
}

func TestSelfReport(t *testing.T) {
	h := selfReport(7*time.Second, 12, &Sample{CPUTempC: 55, CPUTempOK: true, MemAvailableMB: 800, DiskFreePct: 33, DiskOK: true})
	if h.GetService() != selfName || h.GetState() != stOK || h.GetUptimeS() != 7 {
		t.Errorf("self report = %v", h)
	}
	if h.GetCounters()["evaluations"] != 12 || h.GetGauges()["cpu_temp_c"] != 55 ||
		h.GetGauges()["mem_available_mb"] != 800 || h.GetGauges()["disk_free_pct"] != 33 {
		t.Errorf("self report metrics = %v %v", h.GetCounters(), h.GetGauges())
	}
}
