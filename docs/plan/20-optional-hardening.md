# Task 20 (optional): hardening and deferred items

Not on the critical path. Each item is independent; pick by need. Write an ADR when an
item changes a decision.

| Item | What | Spec |
|---|---|---|
| H1 Read-only root | overlayroot / raspi-config overlay for `/`; `/var/lib/perla` on a separate rw ext4 partition (`commit=5`, `noatime`); bind-mount Tailscale and mosquitto state; `update.sh` must temporarily remount rw or run in a service mode | old docs `05` §3.1, §3.4 |
| H2 Hardware watchdog | `RuntimeWatchdogSec=15s`, `RebootWatchdogSec=2min` in `/etc/systemd/system.conf` via a `scripts/` installer | old docs `05` §4 |
| H3 journald limits | `Storage=persistent`, `SystemMaxUse=256M`, rate limits drop-in | old docs `06` §3 |
| H4 systemd hardening | `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `NoNewPrivileges=yes`, `ReadWritePaths=` per unit, `MemoryMax`/`GOMEMLIMIT` per old budget table | old docs `02` §7, `06` §4 |
| H5 canbus-mock replays logger CSV | accept `signals_*.csv` / Parquet from data-logger/archiver (`frame_id,frame_name,signal_name,value,unit,label`) in REPLAY mode in addition to its current format; read DBC path from `perla.yaml` `can_db.main_dbc` instead of hardcoded `can-db/CAN_DB.dbc` (both tools) | `tools/canbus-mock/core/recording.py`, `core/dbc.py` |
| H6 CAN TX safety | before the first TX client: allowlist (empty = TX off), per-ID token bucket, `requested_by` in logs, in can-bridge `Transmit` | old docs `uslugi/can-gateway.md` §5.4 |
| H7 Qt dashboard | rewire `dashboard_driver_display` to `VehicleStateService.Subscribe([DISPLAY])` via Qt GRPC (qtgrpc) or grpc++; QML bindings per old docs `uslugi/dashboard.md` §5 | ADR needed |
| H8 Auto rollback | `update.sh` checks health-monitor `overall` after restart and reverts to the previous ref on failure | old docs `06` §5.2 |
