#!/usr/bin/env bash
# ==============================================================================
# Shared helpers for scripts/. Source it, don't run it:
#   source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPTS_DIR="$ROOT_DIR/scripts"
CONFIG_FILE="$ROOT_DIR/perla.yaml"
LOCAL_CONFIG_FILE="$ROOT_DIR/perla.local.yaml"

# Pinned to the go.einride.tech/can version in services/go.mod
CANTOOL="go.einride.tech/can/cmd/cantool@v0.17.0"

# ------------------------------------------------------------------------------
# Terminal Formatting and Color Detection
# ------------------------------------------------------------------------------
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
    GREEN='\033[0;32m'
    RED='\033[0;31m'
    YELLOW='\033[1;33m'
    BLUE='\033[0;34m'
    CYAN='\033[0;36m'
    BOLD='\033[1m'
    DIM='\033[2m'
    RESET='\033[0m'
else
    GREEN=''
    RED=''
    YELLOW=''
    BLUE=''
    CYAN=''
    BOLD=''
    DIM=''
    RESET=''
fi

# ------------------------------------------------------------------------------
# Logging
# ------------------------------------------------------------------------------
step()  { echo -e "${BOLD}${BLUE}==>${RESET}${BOLD} $*${RESET}"; }
info()  { echo -e "  $*"; }
ok()    { echo -e "  ${GREEN}✓${RESET} $*"; }
warn()  { echo -e "  ${YELLOW}!${RESET} $*" >&2; }
error() { echo -e "${RED}Error:${RESET} $*" >&2; }
die()   { error "$@"; exit 1; }

require_cmd() {
    local cmd
    for cmd in "$@"; do
        command -v "$cmd" >/dev/null 2>&1 || die "Required command not found: '$cmd' (run scripts/check.sh --deps-only)"
    done
}

# Runs a command as root, through sudo when needed
as_root() {
    if [ "$(id -u)" -eq 0 ]; then
        "$@"
    else
        sudo "$@"
    fi
}

# ------------------------------------------------------------------------------
# Config (perla.yaml, overridden by perla.local.yaml)
# ------------------------------------------------------------------------------
# True when 'yq' is mikefarah/yq v4 (the Python 'yq' wrapper has a different syntax)
has_yq() {
    command -v yq >/dev/null 2>&1 && yq --version 2>&1 | grep -q 'mikefarah'
}

# Loads the merged config into PERLA_CONFIG and the variables below.
# Maps are merged key by key, lists (e.g. 'external') in perla.local.yaml replace the team list.
load_config() {
    has_yq || die "mikefarah/yq v4 is required to read perla.yaml (https://github.com/mikefarah/yq)"
    [ -f "$CONFIG_FILE" ] || die "Missing config file: $CONFIG_FILE"

    if [ -f "$LOCAL_CONFIG_FILE" ]; then
        PERLA_CONFIG="$(yq eval-all '. as $f ireduce ({}; . * $f)' "$CONFIG_FILE" "$LOCAL_CONFIG_FILE")" \
            || die "Cannot parse $CONFIG_FILE or $LOCAL_CONFIG_FILE"
    else
        PERLA_CONFIG="$(yq '.' "$CONFIG_FILE")" || die "Cannot parse $CONFIG_FILE"
    fi

    CAN_DB_REPO="$(cfg '.can_db.repo')"
    CAN_DB_REF="$(cfg '.can_db.ref')"
    MAIN_DBC="$(cfg '.can_db.main_dbc')"
    CAN_IFACE="$(cfg '.can.interface')"
    CAN_BITRATE="$(cfg '.can.bitrate')"
    EXTERNAL_COUNT="$(cfg '(.external // []) | length')"

    : "${CAN_DB_REF:=main}"
    : "${CAN_IFACE:=vcan0}"
    : "${CAN_BITRATE:=500000}"
    [ -n "$MAIN_DBC" ] || die "can_db.main_dbc is not set in perla.yaml"
}

# cfg <yq expression>: prints one value of the merged config, empty when unset
cfg() {
    yq "$1 // \"\"" <<<"$PERLA_CONFIG"
}

# validate_config: checks the values that tie services together (endpoints, paths, jobs, the
# health-monitor service lists, services.<name> sections). Prints one problem per line and
# returns 1 when there is any. Needs load_config first.
validate_config() {
    local -a problems=() items=()
    local -A known=() ports=()
    local name value port key item
    while IFS= read -r name; do
        [ -n "$name" ] && known["$name"]=1
    done < <(service_templates)

    while IFS='=' read -r name value; do
        [ -n "$name" ] || continue
        [ -n "${known[$name]:-}" ] || problems+=("endpoints.$name: no service template services/$name/$name.service")
        port="${value##*:}"
        if [[ "$value" != *:* || ! "$port" =~ ^[0-9]+$ ]] || [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
            problems+=("endpoints.$name: '$value' is not host:port with a port 1..65535")
        elif [ -n "${ports[$port]:-}" ]; then
            problems+=("endpoints.$name: port $port is already used by endpoints.${ports[$port]}")
        else
            ports["$port"]="$name"
        fi
    done < <(cfg '(.endpoints // {}) | to_entries | .[] | .key + "=" + (.value | tostring)')

    while IFS='=' read -r key value; do
        [ -n "$key" ] || continue
        [[ "$value" == /* ]] || problems+=("paths.$key: '$value' is not an absolute path")
    done < <(cfg '(.paths // {}) | to_entries | .[] | .key + "=" + (.value | tostring)')

    while IFS='=' read -r name value; do
        [ -n "$name" ] || continue
        [ -f "$ROOT_DIR/services/$name/$name.timer" ] || problems+=("jobs.$name: no timer template services/$name/$name.timer")
        [ -n "$value" ] || problems+=("jobs.$name: period is empty")
    done < <(cfg '(.jobs // {}) | to_entries | .[] | .key + "=" + (.value | tostring)')

    for key in critical normal; do
        IFS=',' read -ra items <<<"$(cfg ".services[\"health-monitor\"].$key")"
        for item in "${items[@]}"; do
            item="${item//[[:space:]]/}"
            [ -z "$item" ] || [ -n "${known[$item]:-}" ] || problems+=("services.health-monitor.$key: unknown service '$item'")
        done
    done

    while IFS= read -r name; do
        [ -z "$name" ] || [ -n "${known[$name]:-}" ] || problems+=("services.$name: no service template services/$name/$name.service")
    done < <(cfg '(.services // {}) | keys | .[]')

    [ ${#problems[@]} -eq 0 ] && return 0
    printf '%s\n' "${problems[@]}"
    return 1
}

# ext_field <index> <field>: prints a field of the external repo at that index
ext_field() {
    cfg ".external[$1].$2"
}

# ext_dir <kind> <name>: folder an external repo is cloned into
ext_dir() {
    case "$1" in
        tool)    echo "$ROOT_DIR/tools/$2_ext" ;;
        service) echo "$ROOT_DIR/services/$2_ext" ;;
        *)       return 1 ;;
    esac
}

# ------------------------------------------------------------------------------
# Monorepo layout
# ------------------------------------------------------------------------------
# Python tool projects: tools/<name>/ with a pyproject.toml, external clones excluded
tool_projects() {
    local dir
    for dir in "$ROOT_DIR"/tools/*/; do
        dir="${dir%/}"
        [[ "$dir" == *_ext ]] && continue
        [ -f "$dir/pyproject.toml" ] && echo "$dir"
    done
}

# Services with a systemd unit template: services/<name>/<name>.service
service_templates() {
    local dir name
    for dir in "$ROOT_DIR"/services/*/; do
        name="$(basename "$dir")"
        [[ "$name" == *_ext ]] && continue
        [ -f "$dir/$name.service" ] && echo "$name"
    done
}

# Services currently installed by scripts/services.sh (/etc/systemd/system/perla-<name>.service)
installed_services() {
    local unit
    for unit in "${PERLA_UNIT_DIR:-/etc/systemd/system}"/perla-*.service; do
        [ -e "$unit" ] || continue
        unit="$(basename "$unit" .service)"
        echo "${unit#perla-}"
    done
}

# Downloads Go modules and syncs every Python tool's virtualenv
install_deps() {
    require_cmd go uv

    step "Downloading Go modules (services)"
    (cd "$ROOT_DIR/services" && go mod download) || die "go mod download failed"
    ok "services"

    step "Syncing Python tools (uv)"
    local dir
    while IFS= read -r dir; do
        [ -n "$dir" ] || continue
        (cd "$dir" && uv sync --quiet) || die "uv sync failed in ${dir#"$ROOT_DIR"/}"
        ok "${dir#"$ROOT_DIR"/}"
    done < <(tool_projects)
}
