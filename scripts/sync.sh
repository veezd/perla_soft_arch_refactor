#!/usr/bin/env bash
# ==============================================================================
# Clones or updates can-db/ and the external repos listed in perla.yaml.
# Repos with local changes or diverged history are skipped, never overwritten.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0")

Clones or fast-forwards can-db/ and every 'external' repo from perla.yaml
(external repos go to tools/<name>_ext or services/<name>_ext).
Exits 1 if any repo was skipped.
EOF
}

case "${1:-}" in
    -h|--help) show_help; exit 0 ;;
    "") ;;
    *) die "Unknown option '$1'" ;;
esac

require_cmd git
load_config

declare -a SKIPPED=()

# sync_repo <label> <dir> <url> <ref>
sync_repo() {
    local label="$1" dir="$2" url="$3" ref="$4"
    local rel="${dir#"$ROOT_DIR"/}"

    if [ -z "$url" ]; then
        warn "$label: no repo URL configured, skipping"
        SKIPPED+=("$label")
        return
    fi

    if [ ! -d "$dir/.git" ]; then
        # can-db/ already exists with only .gitkeep in it, so init in place instead of 'git clone'
        if [ -d "$dir" ] && [ -n "$(ls -A "$dir" | grep -vx '.gitkeep' || true)" ]; then
            warn "$label: $rel exists but is not a git repo, skipping"
            SKIPPED+=("$label")
            return
        fi
        mkdir -p "$dir"
        git -C "$dir" init --quiet
        git -C "$dir" remote add origin "$url"
        info "$label: initialised $rel"
    elif [ "$(git -C "$dir" remote get-url origin 2>/dev/null || true)" != "$url" ]; then
        git -C "$dir" remote set-url origin "$url" 2>/dev/null || git -C "$dir" remote add origin "$url"
        info "$label: origin changed to $url"
    fi

    if ! git -C "$dir" fetch --quiet --tags --prune origin; then
        warn "$label: fetch from $url failed, skipping"
        SKIPPED+=("$label")
        return
    fi

    if [ -n "$(git -C "$dir" status --porcelain --untracked-files=no 2>/dev/null)" ]; then
        warn "$label: $rel has local changes, skipping (commit/stash them or run 'git -C $rel status')"
        SKIPPED+=("$label")
        return
    fi

    local checkout_ok=true
    if git -C "$dir" rev-parse --verify --quiet "refs/remotes/origin/$ref" >/dev/null; then
        # Branch: check it out and fast-forward to origin
        if git -C "$dir" rev-parse --verify --quiet "refs/heads/$ref" >/dev/null; then
            git -C "$dir" checkout --quiet "$ref" || checkout_ok=false
            if $checkout_ok && ! git -C "$dir" merge --quiet --ff-only "origin/$ref" >/dev/null 2>&1; then
                warn "$label: local branch '$ref' diverged from origin/$ref, skipping"
                SKIPPED+=("$label")
                return
            fi
        else
            git -C "$dir" checkout --quiet -B "$ref" --track "origin/$ref" || checkout_ok=false
        fi
    elif git -C "$dir" rev-parse --verify --quiet "$ref^{commit}" >/dev/null; then
        # Tag or commit: detached checkout
        git -C "$dir" checkout --quiet --detach "$ref" || checkout_ok=false
    else
        warn "$label: ref '$ref' not found in $url, skipping"
        SKIPPED+=("$label")
        return
    fi

    if ! $checkout_ok; then
        warn "$label: checkout of '$ref' failed in $rel, skipping"
        SKIPPED+=("$label")
        return
    fi

    ok "$label → $rel @ $ref ($(git -C "$dir" rev-parse --short HEAD))"
}

# ------------------------------------------------------------------------------
# can-db
# ------------------------------------------------------------------------------
step "Syncing can-db"
sync_repo "can-db" "$ROOT_DIR/can-db" "$CAN_DB_REPO" "$CAN_DB_REF"
if [ ! -f "$ROOT_DIR/can-db/$MAIN_DBC" ]; then
    warn "can-db: main DBC '$MAIN_DBC' (can_db.main_dbc) not found in can-db/"
fi

# ------------------------------------------------------------------------------
# External repos
# ------------------------------------------------------------------------------
declare -A CONFIGURED_EXT=()

if [ "$EXTERNAL_COUNT" -gt 0 ]; then
    step "Syncing external repos"
    for ((i = 0; i < EXTERNAL_COUNT; i++)); do
        name="$(ext_field "$i" name)"
        kind="$(ext_field "$i" kind)"
        repo="$(ext_field "$i" repo)"
        ref="$(ext_field "$i" ref)"

        if [ -z "$name" ]; then
            warn "external[$i]: missing 'name', skipping"
            SKIPPED+=("external[$i]")
            continue
        fi
        if ! dir="$(ext_dir "$kind" "$name")"; then
            warn "$name: kind must be 'tool' or 'service' (got '$kind'), skipping"
            SKIPPED+=("$name")
            continue
        fi
        CONFIGURED_EXT["$dir"]=1
        sync_repo "$name" "$dir" "$repo" "${ref:-main}"
    done
fi

# _ext folders that are no longer in the config are only reported
for dir in "$ROOT_DIR"/tools/*_ext "$ROOT_DIR"/services/*_ext; do
    [ -d "$dir" ] || continue
    if [ -z "${CONFIGURED_EXT[$dir]:-}" ]; then
        warn "${dir#"$ROOT_DIR"/} is not listed in perla.yaml (delete it or run 'scripts/clean.sh --all')"
    fi
done

if [ ${#SKIPPED[@]} -gt 0 ]; then
    error "Skipped: ${SKIPPED[*]}"
    exit 1
fi
ok "All repos in sync"
