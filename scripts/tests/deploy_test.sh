#!/usr/bin/env bash
# ==============================================================================
# Tests for the deployment scripts and unit templates (no root, no real systemd):
#   - every unit template follows the reliability rules (G11)
#   - services.sh renders units and installs perla.target into temp dirs
#   - update.sh --ref (checkout of a tag/commit, refusal cases)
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
        check "$name: -health-addr from perla.yaml" grep -q -- '-health-addr @CFG_HEALTH_ADDR@' "$unit"
        check "$name: perla.yaml services.$name.health_addr" test "$(yq ".services[\"$name\"].health_addr" "$REPO/perla.yaml")" = "localhost:50053"
    fi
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
check "can-bridge: flags come from perla.yaml" grep -q '^ExecStart=@BIN@ -i @CAN_IFACE@ -addr @CFG_ADDR@ -health-addr @CFG_HEALTH_ADDR@ -log-level @CFG_LOG_LEVEL@' "$CB"
check "perla.yaml: services.can-bridge.addr" test "$(yq '.services["can-bridge"].addr' "$REPO/perla.yaml")" = "localhost:50051"
check "perla.yaml: services.can-bridge.log_level" test "$(yq '.services["can-bridge"].log_level' "$REPO/perla.yaml")" = "info"

HM="$REPO/services/health-monitor/health-monitor.service"
check "health-monitor: Type=notify" grep -q '^Type=notify' "$HM"
check "health-monitor: WatchdogSec=5" grep -q '^WatchdogSec=5' "$HM"
check "health-monitor: RestartSec=1" grep -q '^RestartSec=1' "$HM"
check "health-monitor: PartOf=perla.target" grep -q '^PartOf=perla.target' "$HM"
check "health-monitor: flags come from perla.yaml" grep -q '^ExecStart=@BIN@ -addr @CFG_ADDR@ -critical=@CFG_CRITICAL@ -normal=@CFG_NORMAL@ -periodic=@CFG_PERIODIC@ -heartbeat-timeout @CFG_HEARTBEAT_TIMEOUT@ -can-iface @CAN_IFACE@ -data-dir @CFG_DATA_DIR@ ' "$HM"
check "perla.yaml: services.health-monitor.addr" test "$(yq '.services["health-monitor"].addr' "$REPO/perla.yaml")" = "localhost:50053"
check "perla.yaml: services.health-monitor.critical" test "$(yq '.services["health-monitor"].critical' "$REPO/perla.yaml")" = "can-bridge,vehicle-state"
check "perla.yaml: services.health-monitor.periodic" test "$(yq '.services["health-monitor"].periodic' "$REPO/perla.yaml")" = "data-archiver=4h"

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
for svc in health-monitor can-bridge data-logger telemetry-uplink data-archiver; do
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
HU="$TMP/units/perla-health-monitor.service"
check "health-monitor unit installed" test -f "$HU"
check "health-monitor unit: ExecStart rendered" grep -q "^ExecStart=$TMP/bin/perla-health-monitor -addr localhost:50053 -critical=can-bridge,vehicle-state -normal=data-logger,telemetry-uplink -periodic=data-archiver=4h -heartbeat-timeout 3s -can-iface vcan0 -data-dir /var/lib/perla -cpu-temp-warn-c 80 -disk-free-warn-pct 10 -min-plausible-year 2026 -log-level info\$" "$HU"
check_fails "health-monitor unit: no placeholders left" grep -q '@[A-Z_]*@' "$HU"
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

echo
echo "deploy tests: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
