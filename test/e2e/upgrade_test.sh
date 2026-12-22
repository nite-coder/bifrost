#!/bin/bash

# E2E Upgrade Test for Bifrost (Master-Worker Architecture)
# This script tests the complete hot reload flow with PID stability:
# 1. Start Master in foreground mode (background via &)
# 2. Trigger upgrade via SIGHUP
# 3. Verify Master PID remains UNCHANGED
# 4. Verify Worker PID has changed (new Worker spawned)
# 5. Verify only one process is listening on port
# 6. Test KeepAlive (Worker crash recovery)
# 7. Verify a reload with a broken configuration keeps the old Worker serving
#
# The script signals only the Master it started and that Master's children: other gateways may run on the machine.

set -e

# Configuration
WORK_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
BIFROST_BIN="${BIFROST_BIN:-$WORK_DIR/bin/bifrost}"
CONFIG_FILE="${CONFIG_FILE:-$WORK_DIR/test/e2e/config.yaml}"
LOGS_DIR="${LOGS_DIR:-$WORK_DIR/logs}"
TEST_PORT="${TEST_PORT:-18001}"
TIMEOUT_SECONDS=30

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

log_info() {
    echo -e "${GREEN}[INFO]${NC} $1"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

MASTER_PID=""
SEEN_WORKERS=""
RUN_DIR="$(mktemp -d)"
RUN_CONFIG="$RUN_DIR/config.yaml"

# is_ours reports whether the PID still runs the binary under test.
is_ours() {
    [ "$(readlink "/proc/$1/exe" 2>/dev/null)" = "$(readlink -f "$BIFROST_BIN")" ]
}

cleanup() {
    log_info "Cleaning up..."
    local pid
    for pid in $MASTER_PID $(get_worker_pids) $SEEN_WORKERS; do
        if is_ours "$pid"; then
            kill -9 "$pid" 2>/dev/null || true
        fi
    done
    rm -rf "$RUN_DIR"
}

trap cleanup EXIT

build_bifrost() {
    if command -v go >/dev/null 2>&1; then
        log_info "Building bifrost..."
        go build -o "$BIFROST_BIN" ./server/bifrost
    else
        log_warn "go command not found, skipping build and using existing binary (if any)."
    fi
}

wait_for_ready() {
    local timeout=$1
    local start_time=$(date +%s)
    
    while true; do
        if ss -tlnp 2>/dev/null | grep -q ":$TEST_PORT"; then
            return 0
        fi
        
        local current_time=$(date +%s)
        local elapsed=$((current_time - start_time))
        if [ $elapsed -ge $timeout ]; then
            log_error "Timeout waiting for server to be ready"
            return 1
        fi
        
        sleep 0.5
    done
}

# Get the PIDs of the Master's Workers
get_worker_pids() {
    if [ -n "$MASTER_PID" ]; then
        ps -o pid=,comm= --ppid "$MASTER_PID" 2>/dev/null | awk '$2 == "bifrost-worker" {print $1}' || true
    fi
}

process_name() {
    ps -o comm= -p "$1" 2>/dev/null || true
}

http_status() {
    curl -s -o /dev/null -w '%{http_code}' --max-time 2 "http://127.0.0.1:$TEST_PORT/alive" || true
}

# The old Worker was stopped about 30 s after SIGHUP when a reload went on without a ready Worker, so requests are
# checked for longer than that.
REJECTED_WATCH_SECONDS=40

# run_rejected_reload_test breaks the configuration, reloads, repairs it and reloads again.
run_rejected_reload_test() {
    local master_log="$LOGS_DIR/e2e_test.log"
    local old_worker_pid=$(get_worker_pids)

    cp "$RUN_CONFIG" "$RUN_CONFIG.good"
    echo "servers: [" >> "$RUN_CONFIG"

    kill -HUP "$MASTER_PID"
    log_info "  Sent SIGHUP with a broken configuration (old Worker $old_worker_pid)"

    local start=$(date +%s%3N) requests=0 failed_requests=0 reported_ms="" now status
    while true; do
        status=$(http_status)
        requests=$((requests + 1))
        if [ "$status" != "200" ]; then
            failed_requests=$((failed_requests + 1))
        fi
        now=$(date +%s%3N)
        if [ -z "$reported_ms" ] && grep -q "hot reload failed" "$master_log"; then
            reported_ms=$((now - start))
        fi
        if [ $((now - start)) -ge $((REJECTED_WATCH_SECONDS * 1000)) ]; then
            break
        fi
        sleep 0.2
    done

    log_info "  Requests: $requests, not answered with 200: $failed_requests"
    log_info "  Failure reported after: ${reported_ms:-never} ms"

    local result=0
    if [ "$failed_requests" -ne 0 ]; then
        log_error "FAIL: requests failed while the configuration was broken"
        result=1
    fi
    if [ -z "$reported_ms" ]; then
        log_error "FAIL: the Master did not log 'hot reload failed'"
        result=1
    fi
    if [ "$(get_worker_pids | tr '\n' ' ')" != "$old_worker_pid " ]; then
        log_error "FAIL: expected only the old Worker $old_worker_pid, found: $(get_worker_pids | tr '\n' ' ')"
        result=1
    else
        log_info "PASS: the old Worker ($old_worker_pid) is still the only Worker"
    fi

    cp "$RUN_CONFIG.good" "$RUN_CONFIG"
    local completed_before=$(grep -c "hot reload completed" "$master_log" || true)
    kill -HUP "$MASTER_PID"
    log_info "  Sent SIGHUP with the repaired configuration"

    local waited=0
    while [ "$(grep -c "hot reload completed" "$master_log" || true)" -le "$completed_before" ] &&
        [ $waited -lt $TIMEOUT_SECONDS ]; do
        sleep 1
        waited=$((waited + 1))
    done
    waited=0
    while kill -0 "$old_worker_pid" 2>/dev/null && [ $waited -lt $TIMEOUT_SECONDS ]; do
        sleep 1
        waited=$((waited + 1))
    done

    local new_worker_pid=$(get_worker_pids | tr '\n' ' ')
    SEEN_WORKERS="$SEEN_WORKERS $new_worker_pid"
    if [ "$(echo $new_worker_pid | wc -w)" -ne 1 ] || [ "$new_worker_pid" = "$old_worker_pid " ]; then
        log_error "FAIL: expected one new Worker after the repair, found: $new_worker_pid"
        result=1
    elif [ "$(http_status)" != "200" ]; then
        log_error "FAIL: the new Worker does not answer"
        result=1
    else
        log_info "PASS: one new Worker ($new_worker_pid) after the repair"
    fi

    return $result
}

# --------------------------------------------------------------------------
# Master-Worker Mode Test
# --------------------------------------------------------------------------
run_master_worker_test() {
    log_info "============================================"
    log_info "Starting E2E Test (Master-Worker Architecture)"
    log_info "============================================"
    
    # Step 1: Start Master in foreground mode
    log_info "Step 1: Starting Master..."
    rm -f "$LOGS_DIR/e2e_test.log"
    
    if ss -tln | grep -q ":$TEST_PORT "; then
        log_error "Port $TEST_PORT is already in use"
        return 1
    fi

    cp "$CONFIG_FILE" "$RUN_CONFIG"
    "$BIFROST_BIN" -c "$RUN_CONFIG" > "$LOGS_DIR/master_stdout.log" 2>&1 &
    MASTER_PID=$!
    sleep 3
    
    if ! wait_for_ready 15; then
        log_error "Failed to start bifrost"
        cat "$LOGS_DIR/master_stdout.log"
        return 1
    fi
    
    # Get Master PID and Worker PID
    local master_pid=$MASTER_PID
    local worker_pids=$(get_worker_pids)
    SEEN_WORKERS="$worker_pids"
    
    log_info "  Master PID: $master_pid"
    log_info "  Worker PIDs: $worker_pids"
    
    if [ "$(process_name "$master_pid")" != "bifrost-master" ]; then
        log_error "FAIL: Master process (bifrost-master) not found"
        return 1
    fi
    log_info "PASS: Master process name is correctly set to 'bifrost-master'"

    if [ -z "$worker_pids" ]; then
        log_error "FAIL: Worker process (bifrost-worker) not found"
        return 1
    fi
    log_info "PASS: Worker process name is correctly set to 'bifrost-worker'"

    local initial_worker_pid=$(echo "$worker_pids" | head -n 1)

    # ----------------------------------------------------------------------
    # Scenario 1: KeepAlive Test (Worker Crashed/Killed)
    # ----------------------------------------------------------------------
    log_info "Step 2: Scenario - KeepAlive Test (Killing Worker)..."
    kill -9 "$initial_worker_pid"
    log_info "  Sent SIGKILL to Worker ($initial_worker_pid)"
    
    sleep 5 # Wait for Master to detect and restart
    
    local current_master_pid=$(kill -0 "$master_pid" 2>/dev/null && echo "$master_pid")
    local new_worker_pids=$(get_worker_pids)
    local new_worker_pid=$(echo "$new_worker_pids" | head -n 1)
    
    log_info "  Master PID after Kill: $current_master_pid"
    log_info "  New Worker PID after Kill: $new_worker_pid"
    
    local failed=0
    if [ "$master_pid" != "$current_master_pid" ]; then
        log_error "FAIL: Master PID changed during KeepAlive test"
        failed=1
    else
        log_info "PASS: Master PID remains constant ($master_pid)"
    fi
    
    if [ -z "$new_worker_pid" ] || [ "$new_worker_pid" = "$initial_worker_pid" ]; then
        log_error "FAIL: Worker did not restart or PID stayed the same"
        failed=1
    else
        log_info "PASS: Worker restarted with new PID ($new_worker_pid)"
    fi

    # ----------------------------------------------------------------------
    # Scenario 2: Hot Reload Test (SIGHUP)
    # ----------------------------------------------------------------------
    log_info "Step 3: Scenario - Hot Reload Test (SIGHUP)..."
    
    # Send SIGHUP to Master
    kill -HUP "$master_pid"
    log_info "  Sent SIGHUP to Master ($master_pid)"
    
    sleep 15 # Wait for reload to complete (including wait for FDs)
    
    local post_upgrade_master_pid=$(kill -0 "$master_pid" 2>/dev/null && echo "$master_pid")
    local final_worker_pids=$(get_worker_pids)
    local final_worker_pid=$(echo "$final_worker_pids" | tail -n 1) # Get the newest one
    SEEN_WORKERS="$SEEN_WORKERS $new_worker_pid $final_worker_pid"

    log_info "  Master PID after Upgrade: $post_upgrade_master_pid"
    log_info "  Worker PID after Upgrade: $final_worker_pid"

    if [ "$master_pid" != "$post_upgrade_master_pid" ]; then
        log_error "FAIL: Master PID changed during Hot Reload"
        failed=1
    else
        log_info "PASS: Master PID remains constant ($master_pid)"
    fi

    if [ "$final_worker_pid" = "$new_worker_pid" ]; then
        log_error "FAIL: Worker PID did not change after upgrade"
        failed=1
    else
        log_info "PASS: New Worker spawned after upgrade ($final_worker_pid)"
    fi

    # ----------------------------------------------------------------------
    # Scenario: Reload With A Broken Configuration
    # ----------------------------------------------------------------------
    log_info "Step 3b: Scenario - Reload with a broken configuration..."
    run_rejected_reload_test || failed=1

    # ----------------------------------------------------------------------
    # Scenario 3: Log Rotation Test (SIGUSR1)
    # ----------------------------------------------------------------------
    log_info "Step 4: Scenario - Log Rotation Test (SIGUSR1)..."
    
    local log_file="$LOGS_DIR/e2e_test.log"
    if [ ! -f "$log_file" ]; then
        log_error "FAIL: Log file $log_file not found"
        failed=1
    else
        local inode_before=$(stat -c %i "$log_file")
        log_info "  Log inode before rotation: $inode_before"
        
        # Simulate logrotate: move file away
        mv "$log_file" "$log_file.old"
        
        # Send SIGUSR1 to Master
        kill -USR1 "$master_pid"
        log_info "  Sent SIGUSR1 to Master ($master_pid)"
        
        sleep 2
        
        if [ ! -f "$log_file" ]; then
            log_error "FAIL: Log file not recreated after SIGUSR1"
            failed=1
        else
            local inode_after=$(stat -c %i "$log_file")
            log_info "  Log inode after rotation: $inode_after"
            
            if [ "$inode_before" = "$inode_after" ]; then
                log_error "FAIL: Log inode did not change after rotation"
                failed=1
            else
                log_info "PASS: Log file rotated and recreated with new inode"
            fi
        fi
    fi

    # ----------------------------------------------------------------------
    # Scenario 4: Graceful Shutdown (SIGTERM)
    # ----------------------------------------------------------------------
    log_info "Step 5: Scenario - Graceful Shutdown (SIGTERM)..."
    kill -TERM "$master_pid"
    log_info "  Sent SIGTERM to Master ($master_pid)"
    
    sleep 5
    
    # A Worker left behind has lost its parent, so it is looked up by the PIDs seen during the run.
    local left="" pid
    for pid in $master_pid $SEEN_WORKERS; do
        if is_ours "$pid"; then
            left="$left $pid"
        fi
    done
    if [ -n "$left" ]; then
        log_error "FAIL: processes left after shutdown:$left"
        failed=1
    else
        log_info "PASS: All processes terminated after SIGTERM"
    fi

    log_info "============================================"
    if [ $failed -eq 0 ]; then
        log_info "Master-Worker E2E Tests: ${GREEN}PASSED${NC}"
        return 0
    else
        log_error "Master-Worker E2E Tests: FAILED"
        return 1
    fi
}

# Main
main() {
    cd "$(dirname "$0")/../.."
    
    build_bifrost
    mkdir -p "$LOGS_DIR"
    
    run_master_worker_test
}

main "$@"
