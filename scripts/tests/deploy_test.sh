#!/usr/bin/env bash
# ==============================================================================
# Tests for the deployment scripts and unit templates (no root, no real systemd):
#   - every unit template follows the reliability rules (G11)
#   - services.sh renders units and installs perla.target into temp dirs
#   - update.sh --ref (checkout of a tag/commit, refusal cases)
#   - mosquitto.sh render/install/status (bridge drop-in, no-overwrite, diff, rollback) and
#     the rendered drop-in validated by the real mosquitto binary when it is installed
#
# Run: scripts/tests/deploy_test.sh
# The scripts under test run from a copy of the repo in a temp dir, with fake
# systemctl/sudo/go/uv on PATH, so nothing outside the temp dir is touched.
# ==============================================================================
set -uo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

PASS=0
FAIL=0
pass() { PASS=$((PASS + 1)); echo "  PASS $1"; }
fail() { FAIL=$((FAIL + 1)); echo "  FAIL $1${2:+: $2}"; }

# check <name> <command...>: passes when the command succeeds
check() {
    local name="$1"
    shift
    if "$@" >/dev/null 2>&1; then pass "$name"; else fail "$name"; fi
}

# check_fails <name> <command...>: passes when the command exits non-zero
check_fails() {
    local name="$1"
    shift
    if "$@" >/dev/null 2>&1; then fail "$name" "expected a non-zero exit"; else pass "$name"; fi
}

# ------------------------------------------------------------------------------
# Fake tools
# ------------------------------------------------------------------------------
FAKEBIN="$TMP/fakebin"
mkdir -p "$FAKEBIN"
cat >"$FAKEBIN/systemctl" <<'EOF'
#!/usr/bin/env bash
echo "systemctl $*" >>"$FAKE_LOG"
# FAKE_IS_ACTIVE=0 makes "systemctl is-active" fail (service did not come up)
[ "${1:-}" = is-active ] && [ "${FAKE_IS_ACTIVE:-1}" = 0 ] && exit 3
exit 0
EOF
cat >"$FAKEBIN/sudo" <<'EOF'
#!/usr/bin/env bash
exec "$@"
EOF
cat >"$FAKEBIN/go" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >>"$FAKE_LOG"
EOF
cp "$FAKEBIN/go" "$FAKEBIN/uv"
sed -i 's/^echo "go/echo "uv/' "$FAKEBIN/uv"
chmod +x "$FAKEBIN"/*
export PATH="$FAKEBIN:$PATH"

# ------------------------------------------------------------------------------
# Sandbox copy of the repo (scripts, unit templates, config), a clone of it as "the car"
# ------------------------------------------------------------------------------
make_sandbox() {
    local dir="$1"
    mkdir -p "$dir/services"
    cp -r "$REPO/scripts" "$REPO/deploy" "$REPO/perla.yaml" "$dir/"
    local f
    for f in "$REPO"/services/*/*.service "$REPO"/services/*/*.timer; do
        [ -f "$f" ] || continue
        mkdir -p "$dir/services/$(basename "$(dirname "$f")")"
        cp "$f" "$dir/services/$(basename "$(dirname "$f")")/"
    done
}

# ==============================================================================
# 1. Unit template lint (G11) on the real templates
# ==============================================================================
echo "== unit templates =="
for unit in "$REPO"/services/*/*.service; do
    name="$(basename "$unit" .service)"
    if [ "$name" != "health-monitor" ]; then # the server itself has no reporter
        check "$name: -health-addr from endpoints.health-monitor" grep -q -- '-health-addr @ADDR_HEALTH_MONITOR@' "$unit"
        check_fails "$name: no own health_addr key" test "$(yq ".services[\"$name\"] | has(\"health_addr\")" "$REPO/perla.yaml")" = "true"
    fi
    check "$name: -log-level from perla.yaml" grep -q -- '-log-level @CFG_LOG_LEVEL@' "$unit"
    [ "$name" = "data-archiver" ] && continue # oneshot job driven by a timer
    check "$name: Type=notify" grep -q '^Type=notify' "$unit"
    check "$name: WatchdogSec=5" grep -q '^WatchdogSec=5$' "$unit"
    check "$name: Restart=always" grep -q '^Restart=always' "$unit"
    check "$name: StartLimitIntervalSec=0" grep -q '^StartLimitIntervalSec=0' "$unit"
    check "$name: WantedBy=perla.target" grep -q '^WantedBy=perla.target' "$unit"
    check_fails "$name: no Requires/BindsTo" grep -qE '^(Requires|BindsTo|Requisite)=' "$unit"
done
check "data-archiver.timer: WantedBy=perla.target" grep -q '^WantedBy=perla.target' "$REPO/services/data-archiver/data-archiver.timer"

CB="$REPO/services/can-bridge/can-bridge.service"
check "can-bridge: ordered after the CAN device" grep -q '^After=.*sys-subsystem-net-devices-@CAN_IFACE@.device' "$CB"
check "can-bridge: Nice=-10" grep -q '^Nice=-10' "$CB"
check "can-bridge: CPUWeight=1000" grep -q '^CPUWeight=1000' "$CB"
check "can-bridge: flags come from perla.yaml" grep -q '^ExecStart=@BIN@ -i @CAN_IFACE@ -addr @ADDR_CAN_BRIDGE@ -health-addr @ADDR_HEALTH_MONITOR@ -log-level @CFG_LOG_LEVEL@' "$CB"
check "perla.yaml: endpoints.can-bridge" test "$(yq '.endpoints["can-bridge"]' "$REPO/perla.yaml")" = "localhost:50051"
check "perla.yaml: endpoints.vehicle-state" test "$(yq '.endpoints["vehicle-state"]' "$REPO/perla.yaml")" = "localhost:50052"
check "perla.yaml: defaults.log_level" test "$(yq '.defaults.log_level' "$REPO/perla.yaml")" = "info"
check "perla.yaml: paths.logs_dir" test "$(yq '.paths.logs_dir' "$REPO/perla.yaml")" = "/var/lib/perla/logs"
check "data-logger and data-archiver share paths.logs_dir" sh -c "grep -q -- '-dir @PATH_LOGS_DIR@' '$REPO/services/data-logger/data-logger.service' && grep -q -- '-logs-dir @PATH_LOGS_DIR@' '$REPO/services/data-archiver/data-archiver.service'"
for name in data-logger telemetry-uplink vehicle-state; do
    check "$name: can-bridge address from endpoints.can-bridge" grep -q -- '@ADDR_CAN_BRIDGE@' "$REPO/services/$name/$name.service"
done

HM="$REPO/services/health-monitor/health-monitor.service"
check "health-monitor: Type=notify" grep -q '^Type=notify' "$HM"
check "health-monitor: WatchdogSec=5" grep -q '^WatchdogSec=5' "$HM"
check "health-monitor: RestartSec=1" grep -q '^RestartSec=1' "$HM"
check "health-monitor: PartOf=perla.target" grep -q '^PartOf=perla.target' "$HM"
check "health-monitor: flags come from perla.yaml" grep -q '^ExecStart=@BIN@ -addr @ADDR_HEALTH_MONITOR@ -critical=@CFG_CRITICAL@ -normal=@CFG_NORMAL@ -periodic=@PERIODIC_JOBS@ -heartbeat-timeout @CFG_HEARTBEAT_TIMEOUT@ -can-iface @CAN_IFACE@ -data-dir @PATH_DATA_DIR@ ' "$HM"
check "perla.yaml: endpoints.health-monitor" test "$(yq '.endpoints["health-monitor"]' "$REPO/perla.yaml")" = "localhost:50053"
check "perla.yaml: services.health-monitor.critical" test "$(yq '.services["health-monitor"].critical' "$REPO/perla.yaml")" = "can-bridge,vehicle-state"
check "perla.yaml: jobs.data-archiver" test "$(yq '.jobs["data-archiver"]' "$REPO/perla.yaml")" = "4h"
check "data-archiver.timer: period from jobs" grep -q '^OnUnitActiveSec=@JOB_PERIOD@$' "$REPO/services/data-archiver/data-archiver.timer"

TARGET="$REPO/deploy/systemd/perla.target"
check "perla.target exists" test -f "$TARGET"
check "perla.target: Description" grep -q '^Description=Perla services' "$TARGET"
check "perla.target: WantedBy=multi-user.target" grep -q '^WantedBy=multi-user.target' "$TARGET"
check_fails "perla.target: no Wants=" grep -q '^Wants=' "$TARGET"

# ==============================================================================
# 2. services.sh into temp dirs
# ==============================================================================
echo "== services.sh install/uninstall =="
SB="$TMP/sb"
make_sandbox "$SB" || { echo "cannot copy the repo"; exit 1; }
mkdir -p "$SB/build" "$TMP/units" "$TMP/bin"
for svc in health-monitor can-bridge data-logger telemetry-uplink data-archiver vehicle-state; do
    printf '#!/bin/sh\n' >"$SB/build/$svc"
    chmod +x "$SB/build/$svc"
done
export FAKE_LOG="$TMP/systemctl.log"
export PERLA_UNIT_DIR="$TMP/units" PERLA_BIN_DIR="$TMP/bin"

: >"$FAKE_LOG"
if "$SB/scripts/services.sh" install >"$TMP/install.out" 2>&1; then pass "install (all) exits 0"; else fail "install (all) exits 0" "$(tail -5 "$TMP/install.out")"; fi
U="$TMP/units/perla-can-bridge.service"
check "can-bridge unit installed" test -f "$U"
check "can-bridge unit: ExecStart rendered" grep -q "^ExecStart=$TMP/bin/perla-can-bridge -i vcan0 -addr localhost:50051 -health-addr localhost:50053 -log-level info\$" "$U"
TU="$TMP/units/perla-telemetry-uplink.service"
check "telemetry-uplink unit: publishes to topic messages" grep -q -- '-topic messages \\$' "$TU"
HU="$TMP/units/perla-health-monitor.service"
check "health-monitor unit installed" test -f "$HU"
check "health-monitor unit: ExecStart rendered" grep -q "^ExecStart=$TMP/bin/perla-health-monitor -addr localhost:50053 -critical=can-bridge,vehicle-state -normal=data-logger,telemetry-uplink -periodic=data-archiver=4h -heartbeat-timeout 3s -can-iface vcan0 -data-dir /var/lib/perla -cpu-temp-warn-c 80 -disk-free-warn-pct 10 -min-plausible-year 2026 -log-level info\$" "$HU"
check_fails "health-monitor unit: no placeholders left" grep -q '@[A-Z_]*@' "$HU"
VU="$TMP/units/perla-vehicle-state.service"
check "vehicle-state unit: @REPO@ rendered as the repo root" grep -q -- "-faults-errors-csv $SB/can-db/errors.csv " "$VU"
check_fails "vehicle-state unit: no placeholders left" grep -q '@[A-Z_]*@' "$VU"
check "health-monitor enabled" grep -q '^systemctl enable --quiet perla-health-monitor.service' "$FAKE_LOG"
check "can-bridge unit: device ordering rendered" grep -q 'sys-subsystem-net-devices-vcan0.device' "$U"
check_fails "can-bridge unit: no placeholders left" grep -q '@[A-Z_]*@' "$U"
check "perla.target installed" test -f "$TMP/units/perla.target"
check "perla.target enabled" grep -q '^systemctl enable --quiet perla.target' "$FAKE_LOG"
check "data-logger enabled" grep -q '^systemctl enable --quiet perla-data-logger.service' "$FAKE_LOG"

# one target install per run, not per service
test "$(grep -c '^systemctl enable --quiet perla.target' "$FAKE_LOG")" = 1 && pass "perla.target enabled once" || fail "perla.target enabled once"

# single service install still installs the target, and is idempotent
: >"$FAKE_LOG"
check "install can-bridge only" "$SB/scripts/services.sh" install can-bridge
check "install of one service installs the target too" test -f "$TMP/units/perla.target"

# uninstall: the target stays while a service remains, goes with the last one
: >"$FAKE_LOG"
"$SB/scripts/services.sh" uninstall can-bridge >/dev/null 2>&1
check "uninstall one: target stays" test -f "$TMP/units/perla.target"
"$SB/scripts/services.sh" uninstall >/dev/null 2>&1
check_fails "uninstall all: target removed" test -e "$TMP/units/perla.target"
check "uninstall all: target disabled" grep -q 'disable.*perla.target' "$FAKE_LOG"

# ==============================================================================
# 2b. Shared settings (endpoints, paths, jobs, defaults) and their validation
# ==============================================================================
echo "== shared settings =="
SH="$TMP/shared"
make_sandbox "$SH" || { echo "cannot copy the repo"; exit 1; }
mkdir -p "$SH/build" "$TMP/sh-units" "$TMP/sh-bin"
for svc in health-monitor can-bridge data-logger telemetry-uplink data-archiver vehicle-state; do
    printf '#!/bin/sh\n' >"$SH/build/$svc"
    chmod +x "$SH/build/$svc"
done
# install_shared <perla.local.yaml content>: installs every service into fresh temp dirs
install_shared() {
    rm -rf "$TMP/sh-units" "$TMP/sh-bin"
    mkdir -p "$TMP/sh-units" "$TMP/sh-bin"
    printf '%s' "$1" >"$SH/perla.local.yaml"
    PERLA_UNIT_DIR="$TMP/sh-units" PERLA_BIN_DIR="$TMP/sh-bin" "$SH/scripts/services.sh" install >"$TMP/shared.out" 2>&1
}
SU="$TMP/sh-units"

# defaults: rendered units equal the old per-service values
install_shared ''
check "shared: install with team config exits 0" test -f "$SU/perla-can-bridge.service"
check "shared: data-logger logs into paths.logs_dir" grep -q -- '-dir /var/lib/perla/logs \\$' "$SU/perla-data-logger.service"
check "shared: data-archiver reads paths.logs_dir" grep -q -- '-logs-dir /var/lib/perla/logs -archive-dir /var/lib/perla/archive ' "$SU/perla-data-archiver.service"
check "shared: vehicle-state state dir from paths" grep -q -- '-state-dir /var/lib/perla/state \\$' "$SU/perla-vehicle-state.service"
check "shared: timer period from jobs" grep -q '^OnUnitActiveSec=4h$' "$SU/perla-data-archiver.timer"
check "shared: telemetry-uplink log level from defaults" grep -q -- '-log-level info$' "$SU/perla-telemetry-uplink.service"
check_fails "shared: no warnings for the team config" grep -q 'is not used by its unit' "$TMP/shared.out"

# one override moves the server and every client
install_shared $'endpoints:\n  can-bridge: localhost:50061\n  health-monitor: 127.0.0.1:50063\n'
check "shared: can-bridge listens on the overridden port" grep -q -- '-addr localhost:50061 -health-addr 127.0.0.1:50063 ' "$SU/perla-can-bridge.service"
for name in data-logger telemetry-uplink; do
    check "shared: $name follows endpoints.can-bridge" grep -q -- '-addr localhost:50061 \\$' "$SU/perla-$name.service"
done
check "shared: vehicle-state follows endpoints.can-bridge" grep -q -- '-bridge-addr localhost:50061 \\$' "$SU/perla-vehicle-state.service"
check "shared: health-monitor listens on endpoints.health-monitor" grep -q -- '-addr 127.0.0.1:50063 ' "$SU/perla-health-monitor.service"
test "$(grep -l -- '-health-addr 127.0.0.1:50063' "$SU"/*.service | wc -l)" = 5 && pass "shared: all 5 reporters follow endpoints.health-monitor" || fail "shared: all 5 reporters follow endpoints.health-monitor"

# defaults.log_level for all, services.<name>.log_level for one
install_shared $'defaults:\n  log_level: warn\nservices:\n  vehicle-state:\n    log_level: debug\n'
check "shared: defaults.log_level reaches can-bridge" grep -q -- '-log-level warn$' "$SU/perla-can-bridge.service"
check "shared: defaults.log_level reaches data-logger" grep -q -- '-log-level warn$' "$SU/perla-data-logger.service"
check "shared: services.vehicle-state.log_level wins over defaults" grep -q -- '-log-level debug \\$' "$SU/perla-vehicle-state.service"

# a job period moves both the timer and health-monitor
install_shared $'jobs:\n  data-archiver: 30m\n'
check "shared: timer follows jobs.data-archiver" grep -q '^OnUnitActiveSec=30m$' "$SU/perla-data-archiver.timer"
check "shared: health-monitor follows jobs.data-archiver" grep -q -- '-periodic=data-archiver=30m ' "$SU/perla-health-monitor.service"

# an old per-service key left in perla.local.yaml is reported, install still works
install_shared $'services:\n  data-logger:\n    bridge_addr: localhost:1\n'
check "shared: obsolete key warned" grep -q 'services.data-logger.bridge_addr is not used by its unit' "$TMP/shared.out"
check_fails "shared: obsolete key not rendered" grep -q 'localhost:1 ' "$SU/perla-data-logger.service"

# validation refuses inconsistent shared settings and installs nothing
install_shared $'endpoints:\n  vehicle-state: localhost:50051\n'
rc=$?
[ "$rc" -ne 0 ] && pass "shared: duplicate port refused" || fail "shared: duplicate port refused"
check "shared: duplicate port named" grep -q 'port 50051 is already used by endpoints.can-bridge' "$TMP/shared.out"
check_fails "shared: duplicate port installs nothing" test -e "$SU/perla-can-bridge.service"
install_shared $'endpoints:\n  can-bridge: localhost\n'
check "shared: address without port refused" grep -q "endpoints.can-bridge: 'localhost' is not host:port" "$TMP/shared.out"
install_shared $'services:\n  health-monitor:\n    critical: can-bridge,can-brigde\n'
check "shared: unknown critical service refused" grep -q "services.health-monitor.critical: unknown service 'can-brigde'" "$TMP/shared.out"
install_shared $'jobs:\n  data-logger: 1h\n'
check "shared: job without a timer refused" grep -q 'jobs.data-logger: no timer template' "$TMP/shared.out"
install_shared $'services:\n  data-loger:\n    fsync_interval: 1s\n'
check "shared: unknown service section refused" grep -q 'services.data-loger: no service template' "$TMP/shared.out"
install_shared $'paths:\n  logs_dir: ""\n'
check "shared: empty path refused" grep -q "paths.logs_dir: '' is not an absolute path" "$TMP/shared.out"
install_shared $'services:\n  data-logger:\n    fsync_interval:\n'
check "shared: key without a value refused" grep -q 'no value in perla.yaml for: @CFG_FSYNC_INTERVAL@' "$TMP/shared.out"
rm -f "$SH/perla.local.yaml"

# ==============================================================================
# 3. update.sh --ref
# ==============================================================================
echo "== update.sh --ref =="
ORIGIN="$TMP/origin.git"
CAR="$TMP/car"
git init -q --bare -b main "$ORIGIN"
git clone -q "$ORIGIN" "$CAR" 2>/dev/null
make_sandbox "$CAR"
# stubs for the heavy steps, they only record that they ran
for step in sync generate build; do
    printf '#!/usr/bin/env bash\necho "%s" >>"$FAKE_LOG"\n' "$step" >"$CAR/scripts/$step.sh"
    chmod +x "$CAR/scripts/$step.sh"
done
git -C "$CAR" add -A
git -C "$CAR" -c user.name=t -c user.email=t@t commit -q -m one
git -C "$CAR" tag v1
echo two >"$CAR/file"
git -C "$CAR" add -A
git -C "$CAR" -c user.name=t -c user.email=t@t commit -q -m two
git -C "$CAR" push -q origin main --tags 2>/dev/null
V2="$(git -C "$CAR" rev-parse HEAD)"
V1="$(git -C "$CAR" rev-parse v1)"
UPD="$CAR/scripts/update.sh"

: >"$FAKE_LOG"
"$UPD" --ref v0.0.0-nonexistent >"$TMP/ref.out" 2>&1
rc=$?
[ "$rc" -ne 0 ] && pass "#4 nonexistent ref exits non-zero" || fail "#4 nonexistent ref exits non-zero" "rc=$rc"
check "#4 nonexistent ref: names the ref" grep -q 'v0.0.0-nonexistent' "$TMP/ref.out"
check_fails "#4 nonexistent ref: sync/generate/build not run" grep -qE '^(sync|generate|build)$' "$FAKE_LOG"
test "$(git -C "$CAR" rev-parse HEAD)" = "$V2" && pass "#4 nonexistent ref: checkout untouched" || fail "#4 nonexistent ref: checkout untouched"
check_fails "#4 nonexistent ref: build dir untouched" test -e "$CAR/build"

: >"$FAKE_LOG"
if "$UPD" --ref v1 >"$TMP/ref.out" 2>&1; then pass "--ref tag exits 0"; else fail "--ref tag exits 0" "$(tail -5 "$TMP/ref.out")"; fi
test "$(git -C "$CAR" rev-parse HEAD)" = "$V1" && pass "--ref tag: HEAD is the tag" || fail "--ref tag: HEAD is the tag"
check_fails "--ref tag: HEAD is detached" git -C "$CAR" symbolic-ref -q HEAD
test "$(grep -E '^(sync|generate|build)$' "$FAKE_LOG" | tr '\n' ' ')" = "sync generate build " && pass "--ref tag: sync, generate, build ran in order" || fail "--ref tag: sync, generate, build ran in order"

: >"$FAKE_LOG"
"$UPD" >"$TMP/detached.out" 2>&1
rc=$?
[ "$rc" -ne 0 ] && pass "detached HEAD without --ref refuses" || fail "detached HEAD without --ref refuses"
check "detached HEAD without --ref: hints git switch main" grep -q 'git switch main' "$TMP/detached.out"
check_fails "detached HEAD without --ref: nothing built" grep -qE '^(sync|generate|build)$' "$FAKE_LOG"

if "$UPD" --ref "$V2" >"$TMP/ref.out" 2>&1; then pass "--ref commit exits 0"; else fail "--ref commit exits 0" "$(tail -5 "$TMP/ref.out")"; fi
test "$(git -C "$CAR" rev-parse HEAD)" = "$V2" && pass "--ref commit: HEAD is the commit" || fail "--ref commit: HEAD is the commit"

# back on a branch the normal flow works again
git -C "$CAR" switch -q main
: >"$FAKE_LOG"
if "$UPD" >"$TMP/normal.out" 2>&1; then pass "normal update on main still works"; else fail "normal update on main still works" "$(tail -5 "$TMP/normal.out")"; fi

# uncommitted changes: refuse to move to another ref
echo dirty >>"$CAR/file"
"$UPD" --ref v1 >"$TMP/dirty.out" 2>&1
rc=$?
[ "$rc" -ne 0 ] && pass "--ref with uncommitted changes refuses" || fail "--ref with uncommitted changes refuses"
test "$(git -C "$CAR" rev-parse HEAD)" = "$V2" && pass "--ref with uncommitted changes: HEAD unchanged" || fail "--ref with uncommitted changes: HEAD unchanged"
git -C "$CAR" checkout -q -- file

check_fails "--ref without a value fails" "$UPD" --ref

# ==============================================================================
# 4. mosquitto.sh: bridge drop-in for pitstop (render, install, no-overwrite, diff, rollback)
# ==============================================================================
echo "== mosquitto.sh =="
check "perla.yaml: telemetry-uplink topic is messages" test "$(yq '.services["telemetry-uplink"].topic' "$REPO/perla.yaml")" = "messages"
check "perla.yaml: mosquitto.pitstop_addr key exists" test "$(yq '.mosquitto | has("pitstop_addr")' "$REPO/perla.yaml")" = "true"

MS="$TMP/ms"
make_sandbox "$MS" || { echo "cannot copy the repo"; exit 1; }
printf 'mosquitto:\n  pitstop_addr: pitstop.example:1883\n' >"$MS/perla.local.yaml"
MOSQ="$MS/scripts/mosquitto.sh"
MDIR="$TMP/etc-mosquitto"
export PERLA_MOSQUITTO_DIR="$MDIR"
STOCK_MAIN=$'# stock config\ninclude_dir '"$MDIR"$'/conf.d\n'
fresh_mosq_dir() {
    rm -rf "$MDIR"
    mkdir -p "$MDIR/conf.d"
    printf '%s' "${1-$STOCK_MAIN}" >"$MDIR/mosquitto.conf"
}

fresh_mosq_dir
"$MOSQ" render >"$TMP/dropin.conf" 2>"$TMP/render.err"
check "render: exits 0 and prints a config" test -s "$TMP/dropin.conf"
for line in 'address pitstop.example:1883' 'topic messages out 1' 'cleansession false' \
    'max_queued_messages 2000' 'max_queued_bytes 200000000' 'persistence true' \
    'autosave_interval 60' 'persistence_location /var/lib/mosquitto/' 'listener 1883 127.0.0.1'; do
    check "render: has '$line'" grep -qx "$line" "$TMP/dropin.conf"
done
check_fails "render: no placeholder left" grep -q '@[A-Z_]*@' "$TMP/dropin.conf"
check_fails "render: no #@unless marker left" grep -q '^#@unless' "$TMP/dropin.conf"

# pitstop_addr unset or malformed: refuse
printf 'mosquitto:\n  pitstop_addr: ""\n' >"$MS/perla.local.yaml"
check_fails "render: empty pitstop_addr is refused" "$MOSQ" render
printf 'mosquitto:\n  pitstop_addr: no-port\n' >"$MS/perla.local.yaml"
check_fails "render: pitstop_addr without port is refused" "$MOSQ" render
printf 'mosquitto:\n  pitstop_addr: pitstop.example:1883\n' >"$MS/perla.local.yaml"

# directives already defined by the main config are not repeated (duplicate persistence_location is fatal)
fresh_mosq_dir $'persistence true\npersistence_location /var/lib/mosquitto/\nlistener 1883 127.0.0.1\nmax_queued_messages 5000\ninclude_dir '"$MDIR"$'/conf.d\n'
"$MOSQ" render >"$TMP/dropin2.conf" 2>/dev/null
check_fails "render: listener not repeated when the main config has one" grep -qE '^(listener|allow_anonymous) ' "$TMP/dropin2.conf"
check_fails "render: persistence_location not repeated" grep -qE '^(persistence|persistence_location|autosave_interval) ' "$TMP/dropin2.conf"
check_fails "render: max_queued_messages not repeated" grep -qE '^max_queued_messages ' "$TMP/dropin2.conf"
check "render: bridge and max_queued_bytes still there" grep -qx 'max_queued_bytes 200000000' "$TMP/dropin2.conf"
check "render: bridge connection still there" grep -qx 'topic messages out 1' "$TMP/dropin2.conf"

# --- the real mosquitto accepts the rendered drop-in (paths redirected into the temp dir) ---
if command -v mosquitto >/dev/null 2>&1 && mosquitto -h 2>&1 | grep -q -- '--test-config'; then
    MPORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
    PDIR="$TMP/mosq-persist"
    mkdir -p "$PDIR"
    redirect() { sed -e "s|/var/lib/mosquitto/|$PDIR/|" -e "s|^listener 1883 |listener $MPORT |" -e 's|^address .*|address 127.0.0.1:9|'; }

    redirect <"$TMP/dropin.conf" >"$TMP/real.conf"
    check "mosquitto --test-config accepts the rendered drop-in" mosquitto -c "$TMP/real.conf" --test-config

    # starts, listens on the local listener, keeps running while the pitstop is unreachable
    printf 'log_dest stderr\n' | cat - "$TMP/real.conf" >"$TMP/run.conf"
    mosquitto -c "$TMP/run.conf" >"$TMP/mosquitto.out" 2>&1 &
    MPID=$!
    up=false
    for _ in $(seq 50); do
        if (exec 3<>"/dev/tcp/127.0.0.1/$MPORT") 2>/dev/null; then up=true; break; fi
        sleep 0.1
    done
    sleep 0.5
    if $up && kill -0 "$MPID" 2>/dev/null; then pass "mosquitto runs with the rendered drop-in and listens"; else fail "mosquitto runs with the rendered drop-in and listens" "$(tail -3 "$TMP/mosquitto.out")"; fi
    kill "$MPID" 2>/dev/null; wait "$MPID" 2>/dev/null

    # a drop-in rendered next to a main config that has persistence_location is valid
    printf 'persistence true\npersistence_location %s/\nlistener %s 127.0.0.1\nallow_anonymous true\n' "$PDIR" "$MPORT" >"$TMP/main.conf"
    redirect <"$TMP/dropin2.conf" | cat "$TMP/main.conf" - >"$TMP/combined.conf"
    check "mosquitto accepts main config + drop-in with skipped duplicates" mosquitto -c "$TMP/combined.conf" --test-config
    # controls: the checks above are able to fail
    redirect <"$TMP/dropin.conf" | cat "$TMP/main.conf" - >"$TMP/naive.conf"
    check_fails "control: without skipping, mosquitto rejects the duplicates" mosquitto -c "$TMP/naive.conf" --test-config
    { cat "$TMP/real.conf"; echo 'not_a_mosquitto_directive 1'; } >"$TMP/bogus.conf"
    check_fails "control: mosquitto rejects an unknown directive" mosquitto -c "$TMP/bogus.conf" --test-config
else
    echo "  SKIP real mosquitto validation (binary or --test-config not available)"
fi

# --- install ---
fresh_mosq_dir
MAIN_SUM="$(sha256sum "$MDIR/mosquitto.conf")"
: >"$FAKE_LOG"
if "$MOSQ" install >"$TMP/minstall.out" 2>&1; then pass "install exits 0"; else fail "install exits 0" "$(tail -5 "$TMP/minstall.out")"; fi
DROPIN="$MDIR/conf.d/perla-bridge.conf"
check "install: drop-in written" grep -qx 'address pitstop.example:1883' "$DROPIN"
test "$(stat -c %a "$DROPIN")" = 644 && pass "install: drop-in mode 0644" || fail "install: drop-in mode 0644"
test "$(sha256sum "$MDIR/mosquitto.conf")" = "$MAIN_SUM" && pass "install: mosquitto.conf is not touched" || fail "install: mosquitto.conf is not touched"
check "install: mosquitto restarted" grep -q '^systemctl restart mosquitto.service' "$FAKE_LOG"
check_fails "install: no diff, no .bak on a first install" test -e "$DROPIN.bak"

: >"$FAKE_LOG"
"$MOSQ" install >"$TMP/minstall2.out" 2>&1
check "install again: reported up to date" grep -q 'up to date' "$TMP/minstall2.out"
check_fails "install again: no .bak" test -e "$DROPIN.bak"

# an existing drop-in that differs: diff shown, old file kept, new one installed
printf '# hand edited\naddress old.example:1883\n' >"$DROPIN"
"$MOSQ" install >"$TMP/minstall3.out" 2>&1
check "install over a changed drop-in: shows the old line" grep -q '^-address old.example:1883' "$TMP/minstall3.out"
check "install over a changed drop-in: shows the new line" grep -q '^+address pitstop.example:1883' "$TMP/minstall3.out"
check "install over a changed drop-in: old file kept as .bak" grep -qx 'address old.example:1883' "$DROPIN.bak"
check "install over a changed drop-in: new file installed" grep -qx 'address pitstop.example:1883' "$DROPIN"

# main config without include_dir: warning, and still never written
fresh_mosq_dir $'# no include here\n'
MAIN_SUM="$(sha256sum "$MDIR/mosquitto.conf")"
"$MOSQ" install >"$TMP/minstall4.out" 2>&1
check "install: warns when mosquitto.conf has no include_dir" grep -q "no 'include_dir $MDIR/conf.d'" "$TMP/minstall4.out"
test "$(sha256sum "$MDIR/mosquitto.conf")" = "$MAIN_SUM" && pass "install: mosquitto.conf untouched without include_dir" || fail "install: mosquitto.conf untouched without include_dir"

# a missing mosquitto.conf is never created
rm -rf "$MDIR"
"$MOSQ" install >/dev/null 2>&1
check_fails "install: mosquitto.conf is never created" test -e "$MDIR/mosquitto.conf"

# mosquitto does not start with the new config: the previous drop-in comes back
fresh_mosq_dir
printf '# previous\naddress old.example:1883\n' >"$MDIR/conf.d/perla-bridge.conf"
FAKE_IS_ACTIVE=0 "$MOSQ" install >"$TMP/minstall5.out" 2>&1
rc=$?
[ "$rc" -ne 0 ] && pass "install: failing restart exits non-zero" || fail "install: failing restart exits non-zero"
check "install: failing restart restores the previous drop-in" grep -qx 'address old.example:1883' "$DROPIN"
fresh_mosq_dir
FAKE_IS_ACTIVE=0 "$MOSQ" install >/dev/null 2>&1
check_fails "install: failing first install removes the drop-in" test -e "$DROPIN"

# status: diff when it differs, exit 0
fresh_mosq_dir
"$MOSQ" install >/dev/null 2>&1
"$MOSQ" status >"$TMP/mstatus.out" 2>&1 && pass "status exits 0" || fail "status exits 0"
check "status: matching drop-in reported" grep -q 'matches the rendered config' "$TMP/mstatus.out"
printf '# edited\n' >>"$DROPIN"
"$MOSQ" status >"$TMP/mstatus2.out" 2>&1
check "status: shows a diff for a changed drop-in" grep -q '^-# edited' "$TMP/mstatus2.out"
rm -f "$DROPIN"
"$MOSQ" status >"$TMP/mstatus3.out" 2>&1
check "status: reports a missing drop-in" grep -q 'is not installed' "$TMP/mstatus3.out"
unset PERLA_MOSQUITTO_DIR

echo
echo "deploy tests: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
