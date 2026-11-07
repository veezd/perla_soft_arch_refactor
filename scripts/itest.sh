#!/usr/bin/env bash
# ==============================================================================
# Full-stack integration test on a virtual CAN bus (plan task 19, architecture §11).
#
# Starts build/can-bridge, health-monitor, vehicle-state, data-logger and (when the
# `mosquitto` binary is installed) telemetry-uplink against vcan0, with temp dirs and free
# ports, feeds frames from tools/itest and asserts on the vehicle-state / health-monitor
# gRPC streams, the logger CSV files and the MQTT topic. Everything is cleaned up on exit.
# Never touches /var/lib/perla or systemd.
# ==============================================================================
set -uo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"
cd "$ROOT_DIR"
export LC_ALL=C # $EPOCHREALTIME and awk use '.' as the decimal separator

show_help() {
    cat <<EOF
Usage: $(basename "$0") [--build] [--keep] [--only N[,N...]]

Runs the 11 integration scenarios against a throw-away stack on a vcan interface.

  --build        Run scripts/build.sh first (otherwise build/<service> must exist)
  --keep         Keep the temp dir (service logs, CSV files) after a successful run
  --only LIST    Run only these scenarios (comma separated, 1-11). The stack is always
                 started; scenario 1 (cold start) is always evaluated

Needs: vcan0 up (scripts/can.sh up vcan0), generated code (scripts/generate.sh), uv, python3.
telemetry-uplink and scenario 10 are skipped when mosquitto is not installed.
Frames are only ever sent to vcan* interfaces. A second run on the same interface is refused.

Environment (defaults in brackets):
  ITEST_CAN_IFACE [vcan0]        virtual CAN interface to use
  ITEST_ORDER                    service start order, space separated (default: random, printed)
  ITEST_COLD_START_S [5]         scenario 1: seconds until everything is OK
  ITEST_STOP_WITHIN_MS [400]     scenario 3: speed must be invalid this long after the last frame
  ITEST_RECONNECT_S [20]         scenario 8: seconds for the services to come back after can-bridge
  ITEST_TMPDIR [\$TMPDIR or /tmp] where the temp dir is created
EOF
}

BUILD=false
KEEP=false
ONLY=()
while [ $# -gt 0 ]; do
    case "$1" in
        --build) BUILD=true; shift ;;
        --keep) KEEP=true; shift ;;
        --only)
            [ $# -ge 2 ] || die "--only needs a list, e.g. --only 2,3"
            IFS=',' read -r -a ONLY <<<"$2"
            shift 2
            ;;
        -h|--help) show_help; exit 0 ;;
        *) die "Unknown option '$1' (see --help)" ;;
    esac
done

IFACE="${ITEST_CAN_IFACE:-vcan0}"
COLD_START_S="${ITEST_COLD_START_S:-5}"
STOP_WITHIN_MS="${ITEST_STOP_WITHIN_MS:-400}"
RECONNECT_S="${ITEST_RECONNECT_S:-20}"
ODO_SEED_KM=1234.5
# 10 s at 1000 rpm on both motors = 21.99 km/h: 21.99 * 9.9 s (99 intervals at 10 Hz) / 3600
ODO_DELTA_KM=0.0605
ODO_DELTA_TOL=0.005

BIN="$ROOT_DIR/build"
ITEST_DIR="$ROOT_DIR/tools/itest"
ITEST="$ITEST_DIR/.venv/bin/itest"

# Frames the test feeds (physical values, encoded from can-db/CAN_DB.dbc by tools/itest)
RPM_L="EngineLeft_STATIC_TPDO1:LeftMotorRPM=1000"
RPM_R="EngineRight_STATIC_TPDO1:RightMotorRPM=1000"
JK_OK="BMSMaster_JK_Pack:BMSMaster_JK_PackVoltage=98,BMSMaster_JK_PackCurrent=-20,BMSMaster_JK_SOC=77,BMSMaster_JK_SOH=95,BMSMaster_JK_StatusFlags=0"
JK_ERR="BMSMaster_JK_Pack:BMSMaster_JK_PackVoltage=98,BMSMaster_JK_PackCurrent=-20,BMSMaster_JK_SOC=77,BMSMaster_JK_SOH=95,BMSMaster_JK_StatusFlags=64"
HB_GEAR="Dashboard_Control:PRND=3"
HB_LIGHTS="Dashboard_Lights:Headlights=1,TurnSignal_Left=0,TurnSignal_Right=0,Emergency=0"
FAULT_ON="MPPT_NODE:raw=0100000000000000"
FAULT_OFF="MPPT_NODE:raw=0000000000000000"

# ------------------------------------------------------------------------------
# Preflight
# ------------------------------------------------------------------------------
require_cmd uv python3 ip awk grep wc flock shuf

case "$IFACE" in
    vcan*) ;;
    *) die "ITEST_CAN_IFACE=$IFACE: the test injects fake frames, only vcan* interfaces are allowed" ;;
esac
ip -o link show dev "$IFACE" 2>/dev/null | grep -qE '<([^>]*,)?UP[,>]' \
    || die "$IFACE does not exist or is down (scripts/can.sh up $IFACE)"

LOCK_FILE="${XDG_RUNTIME_DIR:-/tmp}/perla-itest-$IFACE.lock"
exec 9>"$LOCK_FILE"
flock -n 9 || die "another itest run is using $IFACE (lock: $LOCK_FILE)"

if [ "$BUILD" = true ]; then
    "$SCRIPTS_DIR/build.sh" || die "Build failed"
fi

SERVICES=(can-bridge health-monitor vehicle-state data-logger)
MQTT_ON=false
if command -v mosquitto >/dev/null 2>&1; then
    MQTT_ON=true
    SERVICES+=(telemetry-uplink)
fi
for name in "${SERVICES[@]}"; do
    [ -x "$BIN/$name" ] || die "build/$name is missing (scripts/build.sh, or pass --build)"
done
[ -f "$ROOT_DIR/can-db/CAN_DB.dbc" ] || die "can-db/CAN_DB.dbc is missing (scripts/sync.sh)"
[ -f "$ROOT_DIR/tools/grpc-gen/state/v1/state_pb2.py" ] || die "tools/grpc-gen is not generated (scripts/generate.sh)"

step "Preparing tools/itest"
uv sync --project "$ITEST_DIR" --quiet || die "uv sync failed in tools/itest"
[ -x "$ITEST" ] || die "$ITEST was not installed by uv sync"

# ------------------------------------------------------------------------------
# Process bookkeeping and cleanup
# ------------------------------------------------------------------------------
TMP="$(mktemp -d "${ITEST_TMPDIR:-${TMPDIR:-/tmp}}/perla-itest.XXXXXX")" || die "Cannot create a temp dir"
LOG_DIR="$TMP/log"
STATE_DIR="$TMP/state"
LOGGER_DIR="$TMP/logs"
DATA_DIR="$TMP/data"
mkdir -p "$LOG_DIR" "$STATE_DIR" "$LOGGER_DIR" "$DATA_DIR"

declare -A PID=()
BG_PIDS=()
PASSED=()
FAILED=()
SKIPPED=()

cleanup() {
    local rc=$?
    trap - EXIT INT TERM
    local name pid i
    for pid in "${BG_PIDS[@]}"; do kill -KILL "$pid" 2>/dev/null; done
    for name in "${!PID[@]}"; do kill -TERM "${PID[$name]}" 2>/dev/null; done
    for i in $(seq 1 50); do # up to 5 s for a clean stop (vehicle-state flushes the odometer)
        local any=false
        for name in "${!PID[@]}"; do kill -0 "${PID[$name]}" 2>/dev/null && any=true; done
        [ "$any" = false ] && break
        sleep 0.1
    done
    for name in "${!PID[@]}"; do kill -KILL "${PID[$name]}" 2>/dev/null; done
    wait 2>/dev/null
    if [ "$KEEP" = true ] || [ "$rc" -ne 0 ] || [ ${#FAILED[@]} -gt 0 ]; then
        echo -e "  ${DIM}temp dir kept: $TMP (logs in $LOG_DIR)${RESET}" >&2
    else
        rm -rf "$TMP"
    fi
    exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# start <name> <command...>: background process with its output in $LOG_DIR/<name>.log
start() {
    local name="$1"
    shift
    "$@" 9>&- >"$LOG_DIR/$name.log" 2>&1 & # fd 9 is the run lock: children must not hold it
    PID[$name]=$!
}

# stop_proc <name> [signal]: signal (default TERM) and reap
stop_proc() {
    local name="$1" sig="${2:-TERM}" pid="${PID[$1]:-}"
    [ -n "$pid" ] || return 0
    kill "-$sig" "$pid" 2>/dev/null
    wait "$pid" 2>/dev/null
    unset "PID[$name]"
    return 0
}

# wait_proc <name>: waits for a process that ends by itself, returns its exit status
wait_proc() {
    local name="$1" rc
    wait "${PID[$name]}"
    rc=$?
    unset "PID[$name]"
    return $rc
}

alive() { [ -n "${PID[$1]:-}" ] && kill -0 "${PID[$1]}" 2>/dev/null; }

# wait_until <seconds> <command...>: polls every 0.2 s
wait_until() {
    local limit="$1" i
    shift
    for ((i = 0; i < limit * 5; i++)); do
        "$@" && return 0
        sleep 0.2
    done
    "$@"
}

# ------------------------------------------------------------------------------
# Stack
# ------------------------------------------------------------------------------
read -r BRIDGE_PORT STATE_PORT HEALTH_PORT MQTT_PORT < <(python3 -c '
import socket
socks = [socket.socket() for _ in range(4)]
for s in socks:
    s.bind(("127.0.0.1", 0))
print(*[s.getsockname()[1] for s in socks])
') || die "Cannot find free ports"
BRIDGE_ADDR="127.0.0.1:$BRIDGE_PORT"
STATE_ADDR="127.0.0.1:$STATE_PORT"
HEALTH_ADDR="127.0.0.1:$HEALTH_PORT"

NORMAL="data-logger"
[ "$MQTT_ON" = true ] && NORMAL="data-logger,telemetry-uplink"

start_service() {
    case "$1" in
        can-bridge)
            start can-bridge "$BIN/can-bridge" -i "$IFACE" -addr "$BRIDGE_ADDR" -health-addr "$HEALTH_ADDR" ;;
        health-monitor)
            # Thresholds relaxed so the verdict does not depend on the host's temperature or free disk
            start health-monitor "$BIN/health-monitor" -addr "$HEALTH_ADDR" -can-iface "$IFACE" -data-dir "$DATA_DIR" \
                -critical can-bridge,vehicle-state -normal "$NORMAL" -cpu-temp-warn-c 110 -disk-free-warn-pct 1 ;;
        vehicle-state)
            # Small persist delta so scenario 11 sees a persisted odometer within seconds
            start vehicle-state "$BIN/vehicle-state" -addr "$STATE_ADDR" -bridge-addr "$BRIDGE_ADDR" -health-addr "$HEALTH_ADDR" \
                -state-dir "$STATE_DIR" -odometer-persist-min-delta-km 0.02 ;;
        data-logger)
            start data-logger "$BIN/data-logger" -addr "$BRIDGE_ADDR" -health-addr "$HEALTH_ADDR" -dir "$LOGGER_DIR" \
                -fsync-interval 1s ;;
        telemetry-uplink)
            start telemetry-uplink "$BIN/telemetry-uplink" -addr "$BRIDGE_ADDR" -health-addr "$HEALTH_ADDR" \
                -mqtt-host 127.0.0.1 -mqtt-port "$MQTT_PORT" -send-interval 200ms ;;
        *) die "unknown service $1" ;;
    esac
}

# feeder <name> <itest feed args...>: background frame feeder (until stopped, or its --duration/--count)
feeder() {
    local name="$1"
    shift
    start "feed-$name" "$ITEST" feed --iface "$IFACE" "$@"
}
stop_feeder() { stop_proc "feed-$1" TERM; }

# run_it <command...>: runs it, prints its output indented, returns its status
run_it() {
    local out rc
    out="$("$@" 2>&1)"
    rc=$?
    [ -n "$out" ] && sed 's/^/      /' <<<"$out"
    return $rc
}

# xp <expect args...>: itest expect against the stack
xp() { run_it "$ITEST" expect --state-addr "$STATE_ADDR" --health-addr "$HEALTH_ADDR" "$@"; }

odo_file() { "$ITEST" odo "$STATE_DIR/odometer.json" "$@"; }
count_rows() { cat "$LOGGER_DIR"/signals/signals_*.csv* 2>/dev/null | wc -l; }
fail_note() { echo -e "      ${RED}$*${RESET}"; }

# ------------------------------------------------------------------------------
# Scenarios
# ------------------------------------------------------------------------------
want() {
    [ ${#ONLY[@]} -eq 0 ] && return 0
    local n
    for n in "${ONLY[@]}"; do [ "$n" = "$1" ] && return 0; done
    return 1
}

# scenario <n> <title> <function>: the function returns 0 = pass, 77 = skipped, else fail
scenario() {
    local n="$1" title="$2" fn="$3" rc
    [ "$n" = 1 ] || want "$n" || return 0 # the cold start is always evaluated
    step "Scenario $n: $title"
    "$fn"
    rc=$?
    case $rc in
        0) ok "scenario $n passed"; PASSED+=("$n") ;;
        77) warn "scenario $n skipped"; SKIPPED+=("$n") ;;
        *)
            echo -e "  ${RED}✗${RESET} scenario $n FAILED"
            FAILED+=("$n")
            show_logs
            ;;
    esac
    return 0
}

show_logs() {
    local f
    for f in can-bridge health-monitor vehicle-state data-logger telemetry-uplink; do
        [ -s "$LOG_DIR/$f.log" ] || continue
        echo -e "      ${DIM}--- tail $LOG_DIR/$f.log${RESET}"
        tail -n 6 "$LOG_DIR/$f.log" | sed 's/^/      /'
    done
}

s1_cold_start() {
    # Services were started in $ORDER at $T0; the bus carries gear and lights frames from the beginning.
    # The bus is never silent here, so "OK" is the only acceptable verdict (a silent bus is FAILED, rule 2).
    xp --t0 "$T0" --timeout "$COLD_START_S" \
        --check 'health: overall == OK' \
        --check 'display: system.overall == OK and system.data_link_ok == true and gear == D and gear_freshness == FRESH and lights.freshness == FRESH and lights.headlights == AUTO' \
        --check "display: odometer.valid == true and odometer.freshness == FRESH and odometer.total_km ~= $ODO_SEED_KM:0.001"
}

s2_speed_and_odometer() {
    feeder rpm --hz 10 --duration 10 "$RPM_L" "$RPM_R"
    xp --timeout 6 \
        --check 'speed: valid == true and source == BOTH and speed_kmh ~= 21.99:0.05' \
        --check 'display: speed.freshness == FRESH and speed.speed_kmh ~= 21.99:0.05' || { stop_feeder rpm; return 1; }
    wait_proc feed-rpm || { fail_note "feeder failed"; return 1; }
    local expected
    expected="$(awk -v s="$ODO_SEED_KM" -v d="$ODO_DELTA_KM" 'BEGIN { printf "%.4f", s + d }')"
    xp --timeout 5 --check "odometer: valid == true and total_km ~= $expected:$ODO_DELTA_TOL"
}

s3_speed_stops() {
    # One process feeds, stops and measures from its last frame (a separate client would lose
    # more than the limit to its own start-up)
    run_it "$ITEST" feed --iface "$IFACE" --hz 10 --duration 2 \
        --state-addr "$STATE_ADDR" --within-ms "$STOP_WITHIN_MS" \
        --expect-after 'speed: valid == false' \
        --expect-after 'display: speed.freshness == STALE' \
        "$RPM_L" "$RPM_R"
}

s4_battery_power() {
    feeder jk --hz 1 "$JK_OK"
    xp --timeout 5 \
        --check 'battery: stale == false and voltage_v ~= 98:0.01 and current_a ~= 20:0.01 and power_kw ~= 1.96:0.01 and soc_pct ~= 77:0.01 and soh_pct ~= 95:0.01 and status_flags == 0' \
        --check 'display: battery.freshness == FRESH and battery.stale == false and battery.power_kw ~= 1.96:0.01 and battery.soc_pct ~= 77:0.01'
    local rc=$?
    stop_feeder jk
    return $rc
}

s5_battery_jk_error() {
    feeder jk --hz 1 "$JK_ERR"
    xp --timeout 5 \
        --check 'battery: stale == true and stale_reason == JK_COMM_ERROR and status_flags == 64' \
        --check 'display: battery.freshness == STALE and battery.stale == true'
    local rc=$?
    stop_feeder jk
    return $rc
}

s6_fault_lifecycle() {
    local ready="$TMP/s6.ready" out="$LOG_DIR/s6-expect.log" pid rc
    rm -f "$ready"
    "$ITEST" expect --state-addr "$STATE_ADDR" --timeout 15 --ordered --also faults_active --ready-file "$ready" \
        --check 'fault_event: type == RAISED and fault.node == MPPT and fault.code == 1 and restored == false' \
        --check 'display: faults.total_active == 1 and faults.top[0].node == MPPT' \
        --check 'fault_event: type == CLEARED and fault.node == MPPT' \
        --check 'display: faults.total_active == 0 and faults.top.# == 0' >"$out" 2>&1 &
    pid=$!
    BG_PIDS+=("$pid")
    wait_until 10 test -e "$ready" || { fail_note "expect did not connect"; kill "$pid" 2>/dev/null; sed 's/^/      /' "$out"; return 1; }
    run_it "$ITEST" feed --iface "$IFACE" --count 1 "$FAULT_ON" || return 1
    sleep 1.5
    run_it "$ITEST" feed --iface "$IFACE" --count 1 "$FAULT_OFF" || return 1
    wait "$pid"
    rc=$?
    sed 's/^/      /' "$out"
    return $rc
}

s7_kill_vehicle_state() {
    local before t
    before="$(odo_file)" || { fail_note "no odometer.json"; return 1; }
    t="$EPOCHREALTIME"
    stop_proc vehicle-state KILL
    xp --t0 "$t" --timeout 3 --check 'health: services[vehicle-state].state == OFFLINE and overall == FAILED' || return 1
    start_service vehicle-state
    xp --timeout 15 \
        --check 'health: services[vehicle-state].state == OK and overall == OK' \
        --check "display: system.overall == OK and gear == D and gear_freshness == FRESH and odometer.valid == true and odometer.total_km >= $before"
}

s8_kill_can_bridge() {
    local t rows0 rows1 name
    t="$EPOCHREALTIME"
    stop_proc can-bridge KILL
    xp --t0 "$t" --timeout 5 \
        --check 'health: services[can-bridge].state == OFFLINE and services[vehicle-state].state != OFFLINE and services[data-logger].state != OFFLINE' || return 1
    for name in health-monitor vehicle-state data-logger telemetry-uplink; do
        [ -n "${PID[$name]:-}" ] || continue
        alive "$name" || { fail_note "$name died with can-bridge"; return 1; }
    done
    start_service can-bridge
    xp --timeout "$RECONNECT_S" \
        --check 'health: overall == OK' \
        --check 'display: system.overall == OK and gear_freshness == FRESH' || return 1
    rows0="$(count_rows)"
    rows_grew() { [ "$(count_rows)" -ge $((rows0 + 50)) ]; }
    wait_until 10 rows_grew || { fail_note "logger rows did not resume ($rows0 -> $(count_rows))"; return 1; }
    rows1="$(count_rows)"
    info "signals rows $rows0 -> $rows1 after can-bridge came back"
}

s9_logger_files() {
    local raw_hex files
    raw_hex="$("$ITEST" encode "$JK_OK")" || return 1
    run_it "$ITEST" feed --iface "$IFACE" --hz 2 --count 4 "$JK_OK" || return 1
    logger_has_frame() {
        grep -qhiE ",0x8C,BMSMaster_JK_Pack,BMSMaster_JK_SOC,77(\\.0+)?," "$LOGGER_DIR"/signals/signals_*.csv* 2>/dev/null \
            && grep -qhiE ",0x8C,$raw_hex\$" "$LOGGER_DIR"/raw/raw_*.csv* 2>/dev/null
    }
    wait_until 10 logger_has_frame || { fail_note "fed JK frame not found in $LOGGER_DIR/{signals,raw}"; ls -l "$LOGGER_DIR"/signals "$LOGGER_DIR"/raw | sed 's/^/      /'; return 1; }
    files="$(ls "$LOGGER_DIR"/signals/ | tr '\n' ' ')"
    info "found in signals row and raw row ($raw_hex); signals files: $files"
    compgen -G "$LOGGER_DIR/signals/signals_*.part" >/dev/null || info "note: no signals_*.part left (rotated at the hour boundary), the row is in a closed .csv"
    return 0
}

s10_uplink_publish() {
    [ "$MQTT_ON" = true ] || { info "mosquitto is not installed"; return 77; }
    feeder jk --hz 2 "$JK_OK"
    run_it "$ITEST" mqtt --port "$MQTT_PORT" --topic messages --timeout 10 \
        --frame "BMSMaster_JK_Pack:BMSMaster_JK_SOC=77,BMSMaster_JK_PackVoltage=98" \
        --frame "Dashboard_Control:PRND=3"
    local rc=$?
    stop_feeder jk
    return $rc
}

s11_sigkill_odometer() {
    local base persisted
    base="$(odo_file)" || { fail_note "no odometer.json"; return 1; }
    feeder rpm --hz 10 "$RPM_L" "$RPM_R"
    # The persist threshold is 0.02 km (3.3 s at 21.99 km/h): kill right after the file changed
    persisted="$(odo_file --above "$base" --timeout 15)" || { stop_feeder rpm; fail_note "odometer.json was not updated while driving"; return 1; }
    stop_proc vehicle-state KILL
    stop_feeder rpm
    info "persisted total_km $persisted (was $base), vehicle-state killed with SIGKILL"
    start_service vehicle-state
    xp --timeout 15 --check "odometer: valid == true and total_km >= $persisted and persisted_km >= $persisted" || return 1
    local after
    after="$(odo_file)" || return 1
    awk -v a="$after" -v p="$persisted" 'BEGIN { exit !(a >= p) }' || { fail_note "odometer.json went backwards ($after < $persisted)"; return 1; }
}

final_checks() {
    local name bad=0
    step "Final checks"
    for name in "${SERVICES[@]}"; do
        if alive "$name"; then
            ok "$name still running"
        else
            fail_note "$name is not running"
            bad=1
        fi
    done
    if grep -lE '^(panic:|fatal error:)|goroutine [0-9]+ \[' "$LOG_DIR"/*.log 2>/dev/null; then
        fail_note "panic in the logs above"
        bad=1
    fi
    if [ $bad -ne 0 ]; then
        FAILED+=("final")
        show_logs
    fi
}

# ------------------------------------------------------------------------------
# Run
# ------------------------------------------------------------------------------
step "Starting the stack on $IFACE (temp dir $TMP)"
printf '{"format":1,"total_km":%s,"written_unix_ns":%s000000000}\n' "$ODO_SEED_KM" "$(date +%s)" >"$STATE_DIR/odometer.json"

# The bus is alive before the services start: gear and lights frames at 10 Hz for the whole run
feeder hb --hz 10 "$HB_GEAR" "$HB_LIGHTS"

if [ "$MQTT_ON" = true ]; then
    cat >"$TMP/mosquitto.conf" <<EOF
listener $MQTT_PORT 127.0.0.1
allow_anonymous true
persistence false
log_dest stderr
EOF
    start mosquitto mosquitto -c "$TMP/mosquitto.conf"
    wait_until 5 bash -c "exec 3<>/dev/tcp/127.0.0.1/$MQTT_PORT" 2>/dev/null || die "mosquitto did not start (see $LOG_DIR/mosquitto.log)"
fi

if [ -n "${ITEST_ORDER:-}" ]; then
    read -r -a ORDER <<<"$ITEST_ORDER"
else
    mapfile -t ORDER < <(printf '%s\n' "${SERVICES[@]}" | shuf)
fi
info "start order: ${ORDER[*]} (repeat with ITEST_ORDER=\"${ORDER[*]}\")"
info "ports: can-bridge $BRIDGE_PORT, vehicle-state $STATE_PORT, health-monitor $HEALTH_PORT$([ "$MQTT_ON" = true ] && echo ", mqtt $MQTT_PORT")"
T0="$EPOCHREALTIME"
for name in "${ORDER[@]}"; do start_service "$name"; done

scenario 1 "cold start in any order: health OK, Subscribe(DISPLAY) delivers" s1_cold_start
if [ ${#FAILED[@]} -gt 0 ]; then
    error "the stack did not come up, the other scenarios would only repeat that"
else
    scenario 2 "RPM 1000/1000 at 10 Hz for 10 s: speed 21.99 km/h, odometer +0.06 km" s2_speed_and_odometer
    scenario 3 "RPM frames stop: speed invalid and display STALE within ${STOP_WITHIN_MS} ms" s3_speed_stops
    scenario 4 "JK pack 98 V / -20 A at 1 Hz: power +1.96 kW" s4_battery_power
    scenario 5 "JK StatusFlags bit 6: battery stale JK_COMM_ERROR, display STALE" s5_battery_jk_error
    scenario 6 "MPPT_NODE code then 0: RAISED then CLEARED, display faults empty" s6_fault_lifecycle
    scenario 7 "SIGKILL vehicle-state: OFFLINE within 3 s, restart, display returns" s7_kill_vehicle_state
    scenario 8 "SIGKILL can-bridge: others stay up, reconnect, logger rows resume" s8_kill_can_bridge
    scenario 9 "data-logger files contain the fed frame" s9_logger_files
    scenario 10 "telemetry-uplink publishes a JSON array on 'messages'" s10_uplink_publish
    scenario 11 "SIGKILL vehicle-state right after the odometer persisted" s11_sigkill_odometer
    final_checks
fi

# ------------------------------------------------------------------------------
# Summary
# ------------------------------------------------------------------------------
echo ""
step "Summary"
info "passed:  ${PASSED[*]:-none}"
[ ${#SKIPPED[@]} -gt 0 ] && info "skipped: ${SKIPPED[*]}"
if [ ${#FAILED[@]} -gt 0 ]; then
    echo -e "  ${RED}failed:  ${FAILED[*]}${RESET}"
    exit 1
fi
ok "integration test passed"
exit 0
