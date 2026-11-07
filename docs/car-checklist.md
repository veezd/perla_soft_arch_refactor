# Car acceptance checklist

What the integration test on `vcan0` (`scripts/itest.sh`) cannot prove: real CAN traffic,
real signs, real power cuts. Run it once on the car after every release that touches the
services, and record the results in the table at the end. Spec: plan task 19,
`docs/architecture.md` §8 and §10.

**Observing is safe, injecting is not.** Everything below only reads. Never run
`tools/itest feed` against the car (it refuses non-`vcan` interfaces anyway) and never use
`cansend` on `can0` while the car is powered.

Handy read-only observers (from the repo checkout on the car, or over SSH from a laptop with
the ports forwarded; `uv sync` in `tools/itest` once):

```bash
ITEST=tools/itest/.venv/bin/itest
# one line per second: overall state and the driver warnings
$ITEST expect --health-addr localhost:50053 --check 'health: overall == OK' --timeout 30
# what the dashboard would show
$ITEST expect --state-addr localhost:50052 --check 'display: speed.freshness == FRESH' --timeout 30
# when a check fails, the last message of every kind and each predicate (ok / FAIL) is printed
scripts/services.sh logs            # journalctl -f of all Perla services
```

## 1. Deploy and start

1. `scripts/update.sh --services` on the car (pulls, syncs `can-db/`, generates, builds on
   the device, reinstalls the installed units).
2. `systemctl status perla.target` and `systemctl list-units 'perla-*'`: every service is
   `active (running)`; `perla-data-archiver.timer` is `active (waiting)`.
3. **Pass:** `$ITEST expect --health-addr localhost:50053 --check 'health: overall == OK' --timeout 30`
   passes, with the car powered and the bus alive.

## 2. Import the odometer once

Before the first start of `vehicle-state` on the car (task 13 note): stop the old
`rpi_utilities`, then

```bash
sudo systemctl stop perla-vehicle-state
perla-vehicle-state --odometer-import-legacy /path/to/mileage.txt   # prints old/new value
perla-vehicle-state --odometer-show                                 # valid, same value
sudo systemctl start perla-vehicle-state
```

Without a valid `/var/lib/perla/state/odometer.json` the service reports `FAILED` and
`valid=false` by design (never a silent 0 km).

- **Pass:** `display: odometer.valid == true and odometer.total_km ~= <value from mileage.txt>:0.01`.

## 3. Drive: speed and the battery sign

1. **Speed.** Compare with the old screen (or a reference such as GPS) at 20, 40 and 60 km/h
   steady. **Pass:** within 1 km/h at each point. If it is off by a constant factor, check
   `kmh_per_rpm` (wheel radius and gear ratio) in `perla.yaml`.
2. **Battery sign** (open item, `docs/architecture.md` §10; task 14). While accelerating
   (motors discharging) `display.battery.power_kw` must be **positive**; during regeneration
   or charging it must be negative.
   ```bash
   $ITEST expect --state-addr localhost:50052 --timeout 60 --check 'battery: power_kw > 1 and stale == false'
   ```
   **If it is negative while accelerating:** flip `battery_current_sign` in `perla.yaml` and the
   default in `services/vehicle-state/core/battery/factory.go`, re-run
   `scripts/services.sh install vehicle-state`, and write the finding into the "Result of
   the car check" line in `services/vehicle-state/README.md`.
3. **Odometer.** After a 1 km stretch (trip meter or GPS) `total_km` grew by 1 km ±5 %.
4. **Gear and lights.** P/R/N/D and the headlights/turn signals/hazard match the dashboard
   switches (`vehicle_status`).
5. **Energy.** After about 5 minutes of driving `energy.coverage` rises towards 1 and
   `energy.consumption_kwh_per_km` is plausible (set while moving, unset when standing).

## 4. Pitstop

Needs `mosquitto.pitstop_addr` in `perla.local.yaml` and `scripts/mosquitto.sh install`
(see `services/telemetry-uplink/README.md`).

1. Locally: `mosquitto_sub -h localhost -t messages -C 1 | head -c 300` shows a JSON array of
   `{"type":"update",...}` objects.
2. `systemctl status mosquitto` shows the bridge connected; `scripts/mosquitto.sh status` shows
   no drift of the installed drop-in.
3. **Pass:** the data is visible in Grafana on the pitstop. This needs the telegraf array
   change by the pitstop team (`telemetry-setup`); until it is deployed the pitstop cannot
   parse the batches and this step is blocked, not failed.

## 5. Power cut x10

Cut the key while driving (or at least while the motors are running and the bus is busy),
ten times. Before each cut note the odometer
(`$ITEST expect --state-addr localhost:50052 --check 'odometer: total_km > 0'` prints it on
success, or `perla-vehicle-state --odometer-show` with the service stopped). After each boot:

| Check | Pass |
|-------|------|
| `$ITEST expect --health-addr localhost:50053 --check 'health: overall == OK' --timeout 60` | passes (allow the boot time) |
| odometer | `valid == true`, never lower than the value before the cut minus 0.1 km |
| `ls /var/lib/perla/logs/raw /var/lib/perla/logs/signals` | the file open at the cut was recovered to `.csv` (`journalctl -u perla-data-logger -b` mentions the recovery); no `.part` left from the previous boot |
| `journalctl -u perla-data-archiver -b`, `systemctl list-timers perla-data-archiver.timer` | the archiver runs on schedule (trigger it once with `sudo systemctl start perla-data-archiver`) and finishes without a stuck journal |
| `/var/lib/perla/state/` | `odometer.json` readable, no `odometer.json.corrupt-*` file |

Any `valid=false`, any `.corrupt-*` file, or an odometer that went back by more than 0.1 km is
a failure of the whole step: keep the logs (`journalctl -b -1`) and stop.

## 6. CAN adapter unplugged

1. With the car on and everything `OK`, unplug the CAN adapter (or the bus cable).
2. **Pass:** within about 5 s the dashboard state carries a driver warning:
   `$ITEST expect --state-addr localhost:50052 --timeout 15 --check 'display: system.warnings[*] contains CAN and system.overall == FAILED'`.
   Which text appears depends on what the unplug does to the interface:
   „Brak danych z magistrali CAN" when the interface stays up and the bus is silent,
   „Magistrala CAN wyłączona" when the interface goes down. Note which one you get.
   Speed turns `STALE`/`valid=false`; the odometer stops (no integration without data).
3. Replug. **Pass:** without touching any service, `health: overall == OK` returns within
   about 30 s (can0 is brought back by systemd-networkd, can-bridge restarts every 1 s until
   the interface exists, the other services reconnect with a backoff of at most 10 s), the
   warning disappears and the odometer is unchanged by more than the distance driven.

## Results

| Date | Release (`git describe`) | 1 | 2 | 3 sign | 3 speed | 4 | 5 (cuts ok / 10) | 6 | Notes |
|------|--------------------------|---|---|--------|---------|---|------------------|---|-------|
| | | | | | | | | | |
