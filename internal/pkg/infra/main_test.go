package infra

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// envTestProcess marks every process started from this test binary.
const envTestProcess = "BIFROST_INFRA_TEST_PROCESS"

// TestMain keeps the test binary from multiplying. Code under test starts os.Args[0] again (a worker, or the upgrade
// a SIGHUP triggers), and such a process runs the whole suite unless it is one of the helpers the tests ask for.
func TestMain(m *testing.M) {
	helper := os.Getenv("GO_WANT_HELPER_PROCESS") == "1" || os.Getenv("GO_WANT_LOG_HELPER") == "1"
	if os.Getenv(envTestProcess) == "1" && !helper {
		_, _ = fmt.Fprintln(os.Stderr, "refusing to run: the test binary was started again by the code under test")
		os.Exit(3) //nolint:revive
	}
	_ = os.Setenv(envTestProcess, "1")

	code := m.Run()

	if left := childrenLeft(5 * time.Second); len(left) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "FAIL: child processes left behind (pid state): %v\n", left)
		code = 1
	}
	os.Exit(code) //nolint:revive
}

// childrenLeft returns the children of this process, running or not waited for, that remain after the given time.
func childrenLeft(patience time.Duration) []string {
	deadline := time.After(patience)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		children := childProcesses()
		if len(children) == 0 {
			return nil
		}
		select {
		case <-deadline:
			return children
		case <-ticker.C:
		}
	}
}

func childProcesses() []string {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	self := strconv.Itoa(os.Getpid())

	var children []string
	for _, path := range stats {
		/* #nosec G304 */
		content, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			continue
		}
		// The fields after the parenthesised command name are the state and the parent PID.
		fields := bytes.Fields(content[bytes.LastIndexByte(content, ')')+1:])
		if len(fields) > 1 && string(fields[1]) == self {
			children = append(children, filepath.Base(filepath.Dir(path))+" "+string(fields[0]))
		}
	}
	return children
}
