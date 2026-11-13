#!/usr/bin/env bash
# ==============================================================================
# PERLA Software Architecture - Dependency and Environment Verification Script
# ==============================================================================
# Verifies system environment, Linux kernel CAN support, required development
# tools, Go toolchain, Buf CLI, yq, uv, can-utils, monorepo content (can-db,
# external repos, generated code) and project build health. With --itest it also
# runs the full-stack integration test on vcan (scripts/itest.sh).
# ==============================================================================

set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"
cd "$ROOT_DIR"

# ------------------------------------------------------------------------------
# CLI Flag Defaults
# ------------------------------------------------------------------------------
DEPS_ONLY=false
SKIP_BUILD=false
SKIP_BREAKING=false
STRICT=false
QUIET=false
RUN_ITEST=false

# ------------------------------------------------------------------------------
# Usage Help
# ------------------------------------------------------------------------------
show_help() {
    cat <<EOF
Usage: $(basename "$0") [OPTIONS]

Checks system environment, dependencies, and project health for Perla.

Options:
  --deps-only       Verify only system/environment dependencies (skip build & proto checks)
  --skip-build      Skip compiling, vetting and testing Go services
  --skip-breaking   Skip Protobuf breaking change verification
  --itest           Also run the full-stack integration test (scripts/itest.sh, needs vcan0 up)
  --strict          Treat warnings as failures (exit 1 if warnings > 0)
  --quiet, -q       Only print warnings and errors
  -h, --help        Show this help message and exit

Examples:
  ./scripts/check.sh              # Run full dependency and project verification
  ./scripts/check.sh --deps-only  # Verify local system tools and kernel CAN only
  ./scripts/check.sh --strict     # Require all optional tools and interfaces to be ready
  ./scripts/check.sh --itest      # ...plus the integration test on vcan0 (not part of the default run)
EOF
}

# Parse Command-Line Arguments
while [[ $# -gt 0 ]]; do
    case "$1" in
        --deps-only)
            DEPS_ONLY=true
            shift
            ;;
        --skip-build)
            SKIP_BUILD=true
            shift
            ;;
        --skip-breaking)
            SKIP_BREAKING=true
            shift
            ;;
        --strict)
            STRICT=true
            shift
            ;;
        --itest)
            RUN_ITEST=true
            shift
            ;;
        --quiet|-q)
            QUIET=true
            shift
            ;;
        -h|--help)
            show_help
            exit 0
            ;;
        *)
            echo -e "${RED}Error:${RESET} Unknown option '$1'" >&2
            echo "Run '$(basename "$0") --help' for available options." >&2
            exit 1
            ;;
    esac
done

# ------------------------------------------------------------------------------
# Counters and Collections
# ------------------------------------------------------------------------------
TOTAL_CHECKS=0
PASSED_CHECKS=0
WARNING_CHECKS=0
FAILED_CHECKS=0

declare -a MISSING_PACKAGES=()
declare -a REMEDIATION_TIPS=()

# ------------------------------------------------------------------------------
# Logging & Status Helpers
# ------------------------------------------------------------------------------
log_section() {
    if [ "$QUIET" = false ]; then
        echo ""
        echo -e "${BOLD}${BLUE}=== $1 ===${RESET}"
    fi
}

check_pass() {
    local name="$1"
    local details="${2:-}"
    TOTAL_CHECKS=$((TOTAL_CHECKS + 1))
    PASSED_CHECKS=$((PASSED_CHECKS + 1))
    if [ "$QUIET" = false ]; then
        if [ -n "$details" ]; then
            printf "  [%bPASS%b] %-32s ${DIM}(%s)${RESET}\n" "$GREEN" "$RESET" "$name" "$details"
        else
            printf "  [%bPASS%b] %s\n" "$GREEN" "$RESET" "$name"
        fi
    fi
}

check_warn() {
    local name="$1"
    local reason="${2:-}"
    local tip="${3:-}"
    TOTAL_CHECKS=$((TOTAL_CHECKS + 1))
    WARNING_CHECKS=$((WARNING_CHECKS + 1))
    printf "  [%bWARN%b] %-32s %s\n" "$YELLOW" "$RESET" "$name" "$reason"
    if [ -n "$tip" ]; then
        REMEDIATION_TIPS+=("$name: $tip")
    fi
}

check_fail() {
    local name="$1"
    local reason="${2:-}"
    local tip="${3:-}"
    TOTAL_CHECKS=$((TOTAL_CHECKS + 1))
    FAILED_CHECKS=$((FAILED_CHECKS + 1))
    printf "  [%bFAIL%b] %-32s %s\n" "$RED" "$RESET" "$name" "$reason"
    if [ -n "$tip" ]; then
        REMEDIATION_TIPS+=("$name: $tip")
    fi
}

check_info() {
    if [ "$QUIET" = false ]; then
        local msg="$1"
        printf "  [%bINFO%b] %s\n" "$CYAN" "$RESET" "$msg"
    fi
}

# ------------------------------------------------------------------------------
# Package Manager Detection
# ------------------------------------------------------------------------------
detect_pkg_manager() {
    if command -v dnf >/dev/null 2>&1; then
        echo "dnf"
    elif command -v apt-get >/dev/null 2>&1; then
        echo "apt"
    elif command -v pacman >/dev/null 2>&1; then
        echo "pacman"
    elif command -v zypper >/dev/null 2>&1; then
        echo "zypper"
    elif command -v apk >/dev/null 2>&1; then
        echo "apk"
    else
        echo "unknown"
    fi
}

PKG_MGR="$(detect_pkg_manager)"

# ------------------------------------------------------------------------------
# Version Comparison Helper (SemVer: returns true if $1 >= $2)
# ------------------------------------------------------------------------------
version_ge() {
    [ "$(printf '%s\n' "$1" "$2" | sort -V | head -n1)" = "$2" ]
}

# ------------------------------------------------------------------------------
# Config (falls back to defaults when yq or perla.yaml is unusable, reported below)
# ------------------------------------------------------------------------------
CONFIG_OK=false
if has_yq && (load_config) >/dev/null 2>&1; then
    load_config
    CONFIG_OK=true
else
    CAN_IFACE="vcan0"
    MAIN_DBC="CAN_DB.dbc"
    EXTERNAL_COUNT=0
fi

# ==============================================================================
# Header Banner
# ==============================================================================
if [ "$QUIET" = false ]; then
    echo -e "${BOLD}======================================================================${RESET}"
    echo -e "${BOLD}   PERLA Software Architecture - Dependency & Environment Check      ${RESET}"
    echo -e "${BOLD}======================================================================${RESET}"
fi

# ==============================================================================
# SECTION 1: Operating System & Linux Kernel Platform
# ==============================================================================
log_section "1. Operating System & Linux Platform"

OS_NAME="$(uname -s)"
if [ "$OS_NAME" = "Linux" ]; then
    DISTRO_PRETTY="Linux"
    if [ -f /etc/os-release ]; then
        # shellcheck disable=SC1091
        DISTRO_PRETTY="$(. /etc/os-release && echo "${PRETTY_NAME:-$NAME}")"
    fi
    KERNEL_VER="$(uname -r)"
    check_pass "Operating System" "$DISTRO_PRETTY (kernel $KERNEL_VER)"
else
    check_fail "Operating System" "Detected '$OS_NAME', but Linux is required" \
        "Perla software architecture implicitly runs on Linux due to SocketCAN (PF_CAN) kernel subsystem."
fi

# Check SocketCAN core support in kernel
if [ -d "/proc/net/can" ] || lsmod 2>/dev/null | grep -qE '^can\b' || modinfo can >/dev/null 2>&1; then
    check_pass "Kernel SocketCAN (PF_CAN)" "CAN core available (builtin/module)"
else
    check_warn "Kernel SocketCAN (PF_CAN)" "CAN protocol family not detected in running kernel" \
        "Ensure your Linux kernel has SocketCAN support enabled (CONFIG_CAN)."
fi

# Check virtual CAN (vcan) kernel module (only needed when can.interface is virtual)
if [[ "$CAN_IFACE" == vcan* ]]; then
    if lsmod 2>/dev/null | grep -qE '^vcan\b'; then
        check_pass "Virtual CAN module (vcan)" "Module loaded in kernel"
    elif modinfo vcan >/dev/null 2>&1; then
        check_pass "Virtual CAN module (vcan)" "Module available (loaded by 'scripts/can.sh up')"
    else
        check_warn "Virtual CAN module (vcan)" "Module 'vcan' not found in kernel tree" \
            "Install kernel-modules-extra (or equivalent) to enable virtual CAN bus simulation."
    fi
fi

# Check the configured CAN interface (can.interface in perla.yaml)
if ip link show dev "$CAN_IFACE" >/dev/null 2>&1; then
    CAN_STATE="$(ip -brief link show dev "$CAN_IFACE" 2>/dev/null | awk '{print $2}' || echo 'UNKNOWN')"
    if [ "$CAN_STATE" = "UP" ] || [ "$CAN_STATE" = "UNKNOWN" ]; then
        check_pass "CAN interface '$CAN_IFACE'" "State: $CAN_STATE"
    else
        check_warn "CAN interface '$CAN_IFACE'" "State: $CAN_STATE (interface is DOWN)" \
            "Bring interface UP with: scripts/can.sh up"
    fi
else
    # Check if any other can/vcan interface exists
    OTHER_CAN="$(ls -1 /sys/class/net 2>/dev/null | grep -E '^(can|vcan)' || true)"
    if [ -n "$OTHER_CAN" ]; then
        check_warn "CAN interface '$CAN_IFACE'" "Not found, but other CAN interface(s) exist: $(echo "$OTHER_CAN" | tr '\n' ' ')" \
            "Set can.interface in perla.local.yaml or run: scripts/can.sh up"
    else
        check_warn "CAN interface '$CAN_IFACE'" "Interface does not exist (needed for can-bridge)" \
            "Create and raise it with: scripts/can.sh up"
    fi
fi

# ==============================================================================
# SECTION 2: Core Toolchain & Binaries
# ==============================================================================
log_section "2. Core Development Toolchain"

# Git
if command -v git >/dev/null 2>&1; then
    GIT_VER="$(git --version 2>&1 | awk '{print $3}')"
    check_pass "git" "version $GIT_VER"
else
    check_fail "git" "Command 'git' not found" "Install git using your package manager."
    MISSING_PACKAGES+=("git")
fi

# Go Toolchain
if command -v go >/dev/null 2>&1; then
    GO_RAW="$(go version 2>&1)"
    GO_VER="$(echo "$GO_RAW" | sed -E 's/.*go([0-9]+\.[0-9]+(\.[0-9]+)?).*/\1/')"
    
    # Read expected minimum Go version from services/go.mod if present
    REQ_GO_VER=""
    if [ -f "$ROOT_DIR/services/go.mod" ]; then
        REQ_GO_VER="$(awk '/^go [0-9]/ {print $2}' "$ROOT_DIR/services/go.mod" 2>/dev/null || echo "")"
    fi

    if [ -n "$REQ_GO_VER" ] && ! version_ge "$GO_VER" "$REQ_GO_VER"; then
        check_fail "go" "Installed version $GO_VER < required $REQ_GO_VER (services/go.mod)" \
            "Upgrade Go compiler to version >= $REQ_GO_VER."
    else
        check_pass "go" "version $GO_VER (services requires ${REQ_GO_VER:-any})"
    fi
else
    check_fail "go" "Command 'go' not found" "Install Go compiler (>= 1.22+ recommended)."
    case "$PKG_MGR" in
        apt) MISSING_PACKAGES+=("golang-go") ;;
        *)   MISSING_PACKAGES+=("golang") ;;
    esac
fi

# Buf CLI
if command -v buf >/dev/null 2>&1; then
    BUF_VER="$(buf --version 2>&1 | awk '{print $1}')"
    check_pass "buf" "version $BUF_VER"
else
    check_fail "buf" "Command 'buf' not found" \
        "Install Buf CLI: https://buf.build/docs/installation (or run: go install github.com/bufbuild/buf/cmd/buf@latest)"
fi

# Python 3
if command -v python3 >/dev/null 2>&1; then
    PY_VER="$(python3 --version 2>&1 | awk '{print $2}')"
    check_pass "python3" "version $PY_VER"
else
    check_fail "python3" "Command 'python3' not found" "Install python3."
    MISSING_PACKAGES+=("python3")
fi

# uv (Python tools)
if command -v uv >/dev/null 2>&1; then
    UV_VER="$(uv --version 2>&1 | awk '{print $2}')"
    check_pass "uv" "version $UV_VER"
else
    check_fail "uv" "Command 'uv' not found" \
        "Install uv (manages the Python tools): https://docs.astral.sh/uv/getting-started/installation/"
fi

# yq (mikefarah, reads perla.yaml)
if has_yq; then
    YQ_VER="$(yq --version 2>&1 | awk '{print $NF}')"
    check_pass "yq (mikefarah)" "version $YQ_VER"
elif command -v yq >/dev/null 2>&1; then
    check_fail "yq (mikefarah)" "Found 'yq', but it is not mikefarah/yq v4" \
        "Install mikefarah/yq v4 (Arch: go-yq, other: https://github.com/mikefarah/yq#install)."
else
    check_fail "yq (mikefarah)" "Command 'yq' not found" \
        "Install mikefarah/yq v4 (Arch: go-yq, other: https://github.com/mikefarah/yq#install)."
fi

# perla.yaml
if [ "$CONFIG_OK" = true ]; then
    if [ -f "$LOCAL_CONFIG_FILE" ]; then
        check_pass "perla.yaml" "Loaded with overrides from perla.local.yaml"
    else
        check_pass "perla.yaml" "Loaded"
    fi
    if CONFIG_PROBLEMS="$(validate_config)"; then
        check_pass "perla.yaml shared settings" "endpoints, jobs and service lists consistent"
    else
        check_fail "perla.yaml shared settings" "$(head -n1 <<<"$CONFIG_PROBLEMS")" \
            "All problems: $(tr '\n' ';' <<<"$CONFIG_PROBLEMS")"
    fi
elif has_yq; then
    check_fail "perla.yaml" "Missing, unreadable or can_db.main_dbc not set" \
        "Run 'yq . perla.yaml perla.local.yaml' to find the problem."
fi

# ip (iproute2)
if command -v ip >/dev/null 2>&1; then
    check_pass "ip (iproute2)" "$(command -v ip)"
else
    check_fail "ip (iproute2)" "Command 'ip' not found" "Install iproute2 to manage network/CAN devices."
    case "$PKG_MGR" in
        dnf) MISSING_PACKAGES+=("iproute") ;;
        *)   MISSING_PACKAGES+=("iproute2") ;;
    esac
fi

# ==============================================================================
# SECTION 3: CAN Utilities & Code Generators
# ==============================================================================
log_section "3. CAN Utilities & Code Generators"

# can-utils (candump, cansend, cangen)
CAN_UTILS_PRESENT=true
for tool in candump cansend; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        CAN_UTILS_PRESENT=false
        break
    fi
done

if [ "$CAN_UTILS_PRESENT" = true ]; then
    CAN_UTILS_PATH="$(command -v candump)"
    check_pass "can-utils (candump, cansend)" "Installed in $(dirname "$CAN_UTILS_PATH")"
else
    check_warn "can-utils" "CAN CLI utilities ('candump', 'cansend') not found" \
        "can-utils is strongly recommended for debugging, inspecting, and injecting CAN frames."
    MISSING_PACKAGES+=("can-utils")
fi

# cantool (DBC code generator)
if command -v cantool >/dev/null 2>&1; then
    check_pass "cantool" "Installed in PATH ($(command -v cantool))"
elif command -v go >/dev/null 2>&1; then
    check_pass "cantool" "Available via 'go run $CANTOOL'"
else
    check_warn "cantool" "DBC generator not available" \
        "Required to regenerate Go DBC bindings when can-db/$MAIN_DBC changes."
fi

# ==============================================================================
# SECTION 4: Monorepo Content
# ==============================================================================
if [ "$DEPS_ONLY" = false ]; then
    log_section "4. Monorepo Content"

    # can-db clone and main DBC
    if [ -d "$ROOT_DIR/can-db/.git" ]; then
        check_pass "can-db" "Cloned ($(git -C "$ROOT_DIR/can-db" rev-parse --short HEAD 2>/dev/null || echo 'no commits'))"
    else
        check_fail "can-db" "Not cloned" "Run scripts/sync.sh"
    fi
    if [ -f "$ROOT_DIR/can-db/$MAIN_DBC" ]; then
        check_pass "Main DBC" "can-db/$MAIN_DBC"
    else
        check_fail "Main DBC" "can-db/$MAIN_DBC not found" \
            "Run scripts/sync.sh or fix can_db.main_dbc in perla.yaml."
    fi

    # External repos from perla.yaml
    if [ "$CONFIG_OK" = true ] && [ "$EXTERNAL_COUNT" -gt 0 ]; then
        for ((i = 0; i < EXTERNAL_COUNT; i++)); do
            EXT_NAME="$(ext_field "$i" name)"
            if EXT_DIR="$(ext_dir "$(ext_field "$i" kind)" "$EXT_NAME")" && [ -d "$EXT_DIR/.git" ]; then
                check_pass "External '$EXT_NAME'" "${EXT_DIR#"$ROOT_DIR"/}"
            else
                check_fail "External '$EXT_NAME'" "Not cloned or invalid 'kind'" "Run scripts/sync.sh"
            fi
        done
    fi

    # Generated code
    for GEN_DIR in services/grpc-gen tools/grpc-gen; do
        if [ -n "$(ls -A "$ROOT_DIR/$GEN_DIR" 2>/dev/null)" ]; then
            check_pass "Generated $GEN_DIR" "Present"
        else
            check_fail "Generated $GEN_DIR" "Missing or empty" "Run scripts/generate.sh"
        fi
    done
    if ls "$ROOT_DIR"/services/internal/candb/gen/*.dbc.go >/dev/null 2>&1; then
        check_pass "Generated DBC bindings" "services/internal/candb/gen"
    else
        check_fail "Generated DBC bindings" "No *.dbc.go in services/internal/candb/gen" \
            "Run scripts/generate.sh"
    fi

# ==============================================================================
# SECTION 5: Project Health & Build Verification
# ==============================================================================
    log_section "5. Project Verification & Code Health"

    # Go Module Verification in services/
    if [ -f "$ROOT_DIR/services/go.mod" ] && command -v go >/dev/null 2>&1; then
        if (cd "$ROOT_DIR/services" && go mod verify >/dev/null 2>&1); then
            check_pass "Go Modules (services)" "All module dependencies verified"
        else
            check_fail "Go Modules (services)" "Module verification failed in services/go.sum" \
                "Run '(cd services && go mod tidy)' to resolve module issues."
        fi
    fi

    # Go Build Check for services/can-bridge
    if [ "$SKIP_BUILD" = false ] && [ -d "$ROOT_DIR/services" ] && command -v go >/dev/null 2>&1; then
        if (cd "$ROOT_DIR/services" && go build ./... >/dev/null 2>&1); then
            check_pass "Go Build (services)" "All packages in services/ compile cleanly"
        else
            check_fail "Go Build (services)" "Compilation errors detected" \
                "Run '(cd services && go build ./...)' to view compiler errors."
        fi

        if (cd "$ROOT_DIR/services" && go vet ./... >/dev/null 2>&1); then
            check_pass "Go Vet (services)" "go vet ./... reports nothing"
        else
            check_fail "Go Vet (services)" "go vet found problems" \
                "Run '(cd services && go vet ./...)' to view them."
        fi

        if (cd "$ROOT_DIR/services" && go test ./... >/dev/null 2>&1); then
            check_pass "Go Test (services)" "go test ./... passes"
        else
            check_fail "Go Test (services)" "Failing tests or packages that do not compile" \
                "Run '(cd services && go test ./...)' to view failures."
        fi
    fi

    # MQTT integration test of telemetry-uplink: needs the mosquitto binary (a real broker on a free port)
    if [ "$SKIP_BUILD" = false ] && [ -d "$ROOT_DIR/services" ] && command -v go >/dev/null 2>&1; then
        if command -v mosquitto >/dev/null 2>&1; then
            if (cd "$ROOT_DIR/services" && go test -tags integration ./telemetry-uplink/... >/dev/null 2>&1); then
                check_pass "Go Integration (uplink)" "MQTT test against mosquitto passes"
            else
                check_fail "Go Integration (uplink)" "MQTT integration test fails" \
                    "Run '(cd services && go test -tags integration ./telemetry-uplink/...)' to view failures."
            fi
        else
            check_warn "Go Integration (uplink)" "mosquitto not installed, MQTT integration test skipped" \
                "Install mosquitto (it is also the broker telemetry-uplink publishes to)."
            MISSING_PACKAGES+=("mosquitto")
        fi
    fi

    # Protobuf Breaking Changes Check
    if [ "$SKIP_BREAKING" = false ] && command -v buf >/dev/null 2>&1; then
        GIT_TARGET=".git"
        if [ -f "$ROOT_DIR/.git" ] && command -v git >/dev/null 2>&1; then
            GIT_COMMON="$(git rev-parse --git-common-dir 2>/dev/null || echo "")"
            if [ -n "$GIT_COMMON" ] && [ -d "$GIT_COMMON" ]; then
                GIT_TARGET="$GIT_COMMON"
            fi
        fi

        if [ -d "$ROOT_DIR/$GIT_TARGET" ] || [ -d "$GIT_TARGET" ] || (command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1); then
            if buf breaking --against "${GIT_TARGET}#ref=HEAD" >/dev/null 2>&1; then
                check_pass "Protobuf Breaking Check" "No breaking changes against HEAD"
            else
                if command -v git >/dev/null 2>&1 && git rev-parse --verify HEAD >/dev/null 2>&1; then
                    check_fail "Protobuf Breaking Check" "Detected breaking Protobuf schema changes" \
                        "Run 'buf breaking --against ${GIT_TARGET}#ref=HEAD' for detailed difference report."
                else
                    check_warn "Protobuf Breaking Check" "Cannot resolve git HEAD" \
                        "Skipped breaking check because git HEAD is not currently resolvable."
                fi
            fi
        else
            check_warn "Protobuf Breaking Check" "Git repository not accessible in current environment" \
                "Skipping Protobuf breaking comparison against git history."
        fi
    fi

    # Protobuf Lint Check (informative)
    if command -v buf >/dev/null 2>&1 && [ -f "$ROOT_DIR/buf.yaml" ]; then
        if buf lint >/dev/null 2>&1; then
            check_pass "Protobuf Lint" "Schemas conform to Buf lint configuration"
        else
            check_warn "Protobuf Lint" "Protobuf lint warnings detected" \
                "Run 'buf lint' to review style and convention warnings."
        fi
    fi

    # Full-stack integration test on vcan (opt-in: needs the virtual CAN interface and a few minutes)
    if [ "$RUN_ITEST" = true ]; then
        ITEST_ARGS=()
        [ "$SKIP_BUILD" = false ] && ITEST_ARGS+=(--build)
        ITEST_LOG="$(mktemp)"
        if "$SCRIPTS_DIR/itest.sh" "${ITEST_ARGS[@]}" >"$ITEST_LOG" 2>&1; then
            check_pass "Integration test (vcan)" "scripts/itest.sh: all scenarios pass"
            rm -f "$ITEST_LOG"
        else
            check_fail "Integration test (vcan)" "scripts/itest.sh failed, output in $ITEST_LOG"                 "Run 'scripts/itest.sh' to see the failing scenario. It needs vcan0 up ('scripts/can.sh up vcan0') and generated code."
        fi
    fi
fi

# ==============================================================================
# Summary Report
# ==============================================================================
echo ""
echo -e "${BOLD}======================================================================${RESET}"
echo -e "${BOLD}   Summary: ${TOTAL_CHECKS} checks | ${GREEN}${PASSED_CHECKS} passed${RESET}${BOLD} | ${YELLOW}${WARNING_CHECKS} warnings${RESET}${BOLD} | ${RED}${FAILED_CHECKS} failed${RESET}${BOLD}${RESET}"
echo -e "${BOLD}======================================================================${RESET}"

# Display missing package install commands if any
if [ ${#MISSING_PACKAGES[@]} -gt 0 ]; then
    echo ""
    echo -e "${BOLD}${YELLOW}Missing software packages detected:${RESET}"
    PKGS_STR="${MISSING_PACKAGES[*]}"
    case "$PKG_MGR" in
        dnf)
            echo "  Install via DNF (Fedora/RHEL):"
            echo -e "    ${BOLD}sudo dnf install -y $PKGS_STR${RESET}"
            ;;
        apt)
            echo "  Install via APT (Debian/Ubuntu):"
            echo -e "    ${BOLD}sudo apt update && sudo apt install -y $PKGS_STR${RESET}"
            ;;
        pacman)
            echo "  Install via Pacman (Arch Linux):"
            echo -e "    ${BOLD}sudo pacman -S --noconfirm $PKGS_STR${RESET}"
            ;;
        zypper)
            echo "  Install via Zypper (openSUSE):"
            echo -e "    ${BOLD}sudo zypper install -y $PKGS_STR${RESET}"
            ;;
        *)
            echo "  Please install the following packages using your system's package manager:"
            echo -e "    ${BOLD}$PKGS_STR${RESET}"
            ;;
    esac
fi

# Display remediation suggestions if any
if [ ${#REMEDIATION_TIPS[@]} -gt 0 ]; then
    echo ""
    echo -e "${BOLD}Recommended Actions & Fixes:${RESET}"
    for tip in "${REMEDIATION_TIPS[@]}"; do
        echo -e "  * $tip"
    done
fi

echo ""

# Exit evaluation
if [ "$FAILED_CHECKS" -gt 0 ]; then
    echo -e "${RED}${BOLD}FAILED:${RESET} One or more required dependencies or checks failed."
    exit 1
elif [ "$STRICT" = true ] && [ "$WARNING_CHECKS" -gt 0 ]; then
    echo -e "${RED}${BOLD}FAILED (strict mode):${RESET} Completed with $WARNING_CHECKS warning(s)."
    exit 1
else
    echo -e "${GREEN}${BOLD}SUCCESS:${RESET} All required dependencies and checks are satisfied."
    exit 0
fi
