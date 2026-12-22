package infra

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHelperProcess isn't a real test. It's used to mock a child process.
// It's invoked by fakeExecCommandContext.
func TestHelperProcess(_ *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	// Behave as a worker
	// Check for instructions in args
	args := os.Args
	for _, arg := range args {
		if arg == "FORCE_ERROR" {
			os.Exit(1) //nolint:revive
		}
		if code, found := strings.CutPrefix(arg, "EXIT="); found {
			n, _ := strconv.Atoi(code)
			os.Exit(n) //nolint:revive
		}
		if arg == "HANG" {
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
			select {
			case <-sigCh:
			case <-time.After(time.Minute):
			}
			os.Exit(0) //nolint:revive
		}
		if marker, found := strings.CutPrefix(arg, "USR1="); found {
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, syscall.SIGUSR1)
			/* #nosec G703 */
			_ = os.WriteFile(marker+".listening", nil, 0o600)
			select {
			case <-sigCh:
				/* #nosec G703 */
				_ = os.WriteFile(marker, nil, 0o600)
			case <-time.After(time.Minute):
			}
			<-time.After(time.Minute)
			os.Exit(0) //nolint:revive
		}
		if marker, found := strings.CutPrefix(arg, "IGNORE_TERM="); found {
			signal.Ignore(syscall.SIGTERM)
			/* #nosec G703 */
			_ = os.WriteFile(marker, nil, 0o600)
			<-time.After(time.Minute)
			os.Exit(0) //nolint:revive
		}
	}

	// Simulate work
	// Handle signals for graceful shutdown testing
	_, _ = fmt.Fprintln(os.Stderr, "Helper process started, setting up signal handler")
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	select {
	case sig := <-sigCh:
		_, _ = fmt.Fprintf(os.Stderr, "Helper process received signal: %v\n", sig)
		os.Exit(0) //nolint:revive
	case <-time.After(2 * time.Second):
		_, _ = fmt.Fprintln(os.Stderr, "Helper process timeout")
		os.Exit(0) //nolint:revive
	}
}

func fakeExecCommandContext(ctx context.Context, _ string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestHelperProcess", "--"}
	cs = append(cs, args...)
	/* #nosec G204, G702 */
	cmd := exec.CommandContext(ctx, os.Args[0], cs...)
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1", EnvBifrostRole + "=" + RoleWorker}
	return cmd
}

func TestNewMaster(t *testing.T) {
	t.Run("default options", func(t *testing.T) {
		m := NewMaster(nil)
		assert.NotNil(t, m)
		assert.Equal(t, os.Args[0], m.options.Binary)
		assert.Equal(t, 30*time.Second, m.options.GracefulTimeout)
		assert.Equal(t, MasterStateIdle, m.State())
	})

	t.Run("custom options", func(t *testing.T) {
		opts := &MasterOptions{
			Binary:          "/usr/bin/test",
			ConfigPath:      "/etc/test.yaml",
			GracefulTimeout: 60 * time.Second,
		}
		m := NewMaster(opts)
		assert.Equal(t, "/usr/bin/test", m.options.Binary)
		assert.Equal(t, "/etc/test.yaml", m.options.ConfigPath)
		assert.Equal(t, 60*time.Second, m.options.GracefulTimeout)
	})
}

func TestMasterState(t *testing.T) {
	t.Run("state string representation", func(t *testing.T) {
		assert.Equal(t, "idle", MasterStateIdle.String())
		assert.Equal(t, "running", MasterStateRunning.String())
		assert.Equal(t, "reloading", MasterStateReloading.String())
		assert.Equal(t, "shutting_down", MasterStateShuttingDown.String())
		assert.Equal(t, "unknown", MasterState(99).String())
	})
}

func TestMaster_WorkerPID(t *testing.T) {
	t.Run("no worker running", func(t *testing.T) {
		m := NewMaster(nil)
		assert.Equal(t, 0, m.WorkerPID())
	})
}

func TestMaster_Shutdown(t *testing.T) {
	t.Run("shutdown from idle state", func(t *testing.T) {
		m := NewMaster(nil)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		err := m.Shutdown(ctx)
		require.NoError(t, err)
		assert.Equal(t, MasterStateShuttingDown, m.State())
	})

	t.Run("shutdown is idempotent", func(t *testing.T) {
		m := NewMaster(nil)

		ctx := context.Background()
		err := m.Shutdown(ctx)
		require.NoError(t, err)

		// Second shutdown should be no-op
		err = m.Shutdown(ctx)
		require.NoError(t, err)
	})
}

func TestIsWorker(t *testing.T) {
	t.Run("not a worker", func(t *testing.T) {
		os.Unsetenv(EnvBifrostRole)
		assert.False(t, IsWorker())
	})

	t.Run("is a worker", func(t *testing.T) {
		t.Setenv(EnvBifrostRole, RoleWorker)
		assert.True(t, IsWorker())
	})
}

func TestGetControlSocketPath(t *testing.T) {
	t.Run("not set", func(t *testing.T) {
		os.Unsetenv("BIFROST_CONTROL_SOCKET")
		assert.Empty(t, GetControlSocketPath())
	})

	t.Run("is set", func(t *testing.T) {
		encoded := base64.StdEncoding.EncodeToString([]byte("/tmp/test.sock"))
		t.Setenv("BIFROST_CONTROL_SOCKET", encoded)
		assert.Equal(t, "/tmp/test.sock", GetControlSocketPath())
	})

	t.Run("invalid base64", func(t *testing.T) {
		t.Setenv("BIFROST_CONTROL_SOCKET", "not-valid-base64!!!")
		assert.Empty(t, GetControlSocketPath())
	})
}

func TestMaster_SpawnWorker(t *testing.T) {
	// Swap execCommandContext
	oldExec := execCommandContext
	execCommandContext = fakeExecCommandContext
	defer func() { execCommandContext = oldExec }()

	t.Run("spawn success", func(t *testing.T) {
		m := NewMaster(&MasterOptions{
			Binary: "/bin/echo",
			Args:   []string{"hello"},
		})

		// Initialize control plane (needed for socket path)
		m.controlPlane = NewControlPlane(nil)

		cmd, err := m.spawnWorker(context.Background(), nil, nil)
		require.NoError(t, err)
		assert.NotNil(t, cmd)
		assert.NotNil(t, cmd.Process)

		// Wait for process to exit
		state, err := cmd.Process.Wait()
		require.NoError(t, err)
		assert.Equal(t, 0, state.ExitCode())
	})

	t.Run("spawn failure", func(t *testing.T) {
		// Mock failure
		oldExecCtx := execCommandContext
		execCommandContext = func(_ context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.Command("non-existent-binary-xyz-12345")
		}
		defer func() { execCommandContext = oldExecCtx }()

		m := NewMaster(&MasterOptions{
			Binary: "should-fail",
		})
		m.controlPlane = NewControlPlane(nil)

		cmd, err := m.spawnWorker(context.Background(), nil, nil)
		require.Error(t, err)
		assert.Nil(t, cmd)
	})
}

func TestMaster_SpawnWorker_UserGroup(t *testing.T) {
	// Swap execCommandContext
	oldExec := execCommandContext
	execCommandContext = fakeExecCommandContext
	defer func() { execCommandContext = oldExec }()

	// Swap startCommand
	oldStart := startCommand
	startCommand = func(cmd *exec.Cmd) error {
		if cmd.Process == nil {
			cmd.Process = &os.Process{Pid: 12345}
		}
		return nil
	}
	defer func() { startCommand = oldStart }()

	// Mock User/Group lookup
	oldLookupUser := lookupUser
	oldLookupGroup := lookupGroup
	defer func() {
		lookupUser = oldLookupUser
		lookupGroup = oldLookupGroup
	}()

	mockUsers := map[string]*user.User{
		"testuser":  {Uid: "1001", Gid: "1001"},
		"otheruser": {Uid: "1002", Gid: "1002"},
	}
	mockGroups := map[string]*user.Group{
		"testgroup":  {Gid: "2001"},
		"othergroup": {Gid: "2002"},
	}

	lookupUser = func(username string) (*user.User, error) {
		if u, ok := mockUsers[username]; ok {
			return u, nil
		}
		return nil, user.UnknownUserError(username)
	}

	lookupGroup = func(name string) (*user.Group, error) {
		if g, ok := mockGroups[name]; ok {
			return g, nil
		}
		return nil, user.UnknownGroupError(name)
	}

	t.Run("user only (use primary group)", func(t *testing.T) {
		m := NewMaster(&MasterOptions{
			Binary: "test",
			User:   "testuser",
		})
		m.controlPlane = NewControlPlane(nil)

		cmd, err := m.spawnWorker(context.Background(), nil, nil)
		require.NoError(t, err)
		require.NotNil(t, cmd.SysProcAttr)
		require.NotNil(t, cmd.SysProcAttr.Credential)
		assert.Equal(t, uint32(1001), cmd.SysProcAttr.Credential.Uid)
		assert.Equal(t, uint32(1001), cmd.SysProcAttr.Credential.Gid)
	})

	t.Run("group only (keep current uid, change gid)", func(t *testing.T) {
		m := NewMaster(&MasterOptions{
			Binary: "test",
			Group:  "testgroup",
		})
		m.controlPlane = NewControlPlane(nil)

		currentUID := os.Getuid()
		cmd, err := m.spawnWorker(context.Background(), nil, nil)
		require.NoError(t, err)
		require.NotNil(t, cmd.SysProcAttr)
		require.NotNil(t, cmd.SysProcAttr.Credential)
		/* #nosec G115 */
		assert.Equal(t, uint32(currentUID), cmd.SysProcAttr.Credential.Uid)
		assert.Equal(t, uint32(2001), cmd.SysProcAttr.Credential.Gid)
	})

	t.Run("user and group", func(t *testing.T) {
		m := NewMaster(&MasterOptions{
			Binary: "test",
			User:   "testuser",
			Group:  "testgroup",
		})
		m.controlPlane = NewControlPlane(nil)

		cmd, err := m.spawnWorker(context.Background(), nil, nil)
		require.NoError(t, err)
		require.NotNil(t, cmd.SysProcAttr)
		require.NotNil(t, cmd.SysProcAttr.Credential)
		assert.Equal(t, uint32(1001), cmd.SysProcAttr.Credential.Uid)
		assert.Equal(t, uint32(2001), cmd.SysProcAttr.Credential.Gid)
	})

	t.Run("neither (inherit)", func(t *testing.T) {
		m := NewMaster(&MasterOptions{
			Binary: "test",
		})
		m.controlPlane = NewControlPlane(nil)

		cmd, err := m.spawnWorker(context.Background(), nil, nil)
		require.NoError(t, err)
		// Assuming default behavior is nil SysProcAttr or nil Credential if not set
		if cmd.SysProcAttr != nil {
			assert.Nil(t, cmd.SysProcAttr.Credential)
		}
	})

	t.Run("invalid user", func(t *testing.T) {
		m := NewMaster(&MasterOptions{
			Binary: "test",
			User:   "invalid",
		})
		m.controlPlane = NewControlPlane(nil)

		_, err := m.spawnWorker(context.Background(), nil, nil)
		require.Error(t, err)
	})
}

func TestMaster_HandleReload_NotRunning(t *testing.T) {
	m := NewMaster(nil)

	ctx := context.Background()
	err := m.handleReload(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot reload in state")
}

func TestMaster_HandleControlMessage(t *testing.T) {
	m := NewMaster(nil)

	t.Run("ready message signals channel", func(t *testing.T) {
		msg := &ControlMessage{
			Type:      MessageTypeReady,
			WorkerPID: 123,
		}
		m.handleControlMessage(nil, msg)

		select {
		case <-m.readyCh:
			// Success
		case <-time.After(100 * time.Millisecond):
			t.Error("readyCh did not receive signal")
		}
	})

	t.Run("register message logs only", func(_ *testing.T) {
		msg := &ControlMessage{
			Type:      MessageTypeRegister,
			WorkerPID: 123,
		}
		// Should not panic or block
		m.handleControlMessage(nil, msg)
	})
}

func TestMaster_HandleReload(t *testing.T) {
	// Swap execCommandContext
	oldExec := execCommandContext
	execCommandContext = fakeExecCommandContext
	defer func() { execCommandContext = oldExec }()

	t.Run("successful reload", func(t *testing.T) {
		m := NewMaster(nil)
		m.controlPlane = NewControlPlane(nil) // Needed for socket path

		// 1. Start initial worker
		err := m.spawnAndWatch(context.Background())
		require.NoError(t, err)
		assert.Equal(t, MasterStateRunning, m.State())

		// 2. Trigger reload
		// Since we mocked spawnWorker, we don't need real IPC.
		// However, handleReload sends messages to old worker.
		// We need to Mock ControlPlane or ensure SendMessage doesn't block/fail fatally.
		// SendMessage uses m.conns which requires the worker to have connected.
		// In this mocked test, no worker connects to CP. SendMessage will fail.
		// Master logs warning but continues spawn.

		// The new worker is a helper process, so report ready for it as soon as it starts.
		oldStart := startCommand
		defer func() { startCommand = oldStart }()
		startCommand = func(cmd *exec.Cmd) error {
			if e := cmd.Start(); e != nil {
				return e
			}
			reportReady(m, cmd.Process.Pid)
			return nil
		}

		err = m.handleReload(context.Background())
		require.NoError(t, err)
		assert.Equal(t, MasterStateRunning, m.State())

		// Trigger shutdown
		_ = m.Shutdown(context.Background())

		assert.Eventually(t, func() bool {
			return m.State() == MasterStateShuttingDown
		}, 2*time.Second, 100*time.Millisecond)
	})
}

func TestMaster_Run(t *testing.T) {
	// Swap execCommandContext
	oldExec := execCommandContext
	execCommandContext = fakeExecCommandContext
	defer func() { execCommandContext = oldExec }()

	t.Run("run and shutdown context", func(t *testing.T) {
		m := NewMaster(nil)
		// Use unique socket path
		socketPath := TempSocketPath(t, "test1.sock")
		m.controlPlane = NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})

		ctx, cancel := context.WithCancel(context.Background())

		// Run in background
		errCh := make(chan error, 1)
		go func() {
			errCh <- m.Run(ctx)
		}()

		// Wait for start
		assert.Eventually(t, func() bool {
			return m.State() == MasterStateRunning
		}, 2*time.Second, 100*time.Millisecond)

		// Simulate worker readiness
		pid := m.WorkerPID()
		conn, err := net.Dial("unix", socketPath)
		require.NoError(t, err)
		_ = json.NewEncoder(conn).Encode(&ControlMessage{
			Type:      MessageTypeReady,
			WorkerPID: pid,
		})
		_ = conn.Close()

		// Wait for Master to process readiness (it will move past m.readyCh consume)
		assert.Eventually(t, func() bool {
			return m.WorkerPID() == pid
		}, 2*time.Second, 100*time.Millisecond)

		// Trigger stop
		_ = m.Shutdown(context.Background())

		// Cancel context just in case
		cancel()

		// Wait for exit
		select {
		case err := <-errCh:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not exit")
		}
	})

	t.Run("run and stop channel", func(t *testing.T) {
		m := NewMaster(nil)
		// Use unique socket path
		socketPath := TempSocketPath(t, "test2.sock")
		m.controlPlane = NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})

		// Run in background
		errCh := make(chan error, 1)
		go func() {
			errCh <- m.Run(context.Background())
		}()

		assert.Eventually(t, func() bool {
			return m.State() == MasterStateRunning
		}, 2*time.Second, 100*time.Millisecond)

		// Simulate worker readiness
		pid := m.WorkerPID()
		conn, err := net.Dial("unix", socketPath)
		require.NoError(t, err)
		_ = json.NewEncoder(conn).Encode(&ControlMessage{
			Type:      MessageTypeReady,
			WorkerPID: pid,
		})
		_ = conn.Close()

		// Wait for Master to confirm readiness
		assert.Eventually(t, func() bool {
			return m.WorkerPID() == pid
		}, 2*time.Second, 100*time.Millisecond)

		// Trigger stop via Shutdown
		_ = m.Shutdown(context.Background())

		select {
		case err := <-errCh:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not exit")
		}
	})
}

func TestMaster_FDTransfer(t *testing.T) {
	m := NewMaster(nil)
	socketPath := TempSocketPath(t, "fd_transfer.sock")
	m.controlPlane = NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})

	m.controlPlane.SetFDHandler(func(fds []*os.File, keys []string) {
		m.handleFDTransfer(fds, keys)
	})

	require.NoError(t, m.controlPlane.Listen())
	defer m.controlPlane.Close()

	ctx := t.Context()

	go func() {
		_ = m.controlPlane.Accept(ctx)
	}()

	// Connect worker
	wcp := NewWorkerControlPlane(socketPath)
	require.NoError(t, wcp.Connect())
	defer wcp.Close()

	// Send FD
	f, err := os.CreateTemp(t.TempDir(), "test_fd")
	require.NoError(t, err)
	defer f.Close()

	err = wcp.SendFDs([]*os.File{f}, []string{"test_key"})
	require.NoError(t, err)

	select {
	case listenerInfo := <-m.listenerDataCh:
		assert.NotNil(t, listenerInfo)
		assert.Equal(t, "test_key", listenerInfo.keys[0])
		_ = listenerInfo.fds[0].Close()
	case <-time.After(1 * time.Second):
		t.Fatal("timeout waiting for FD transfer")
	}

	// Test case: Channel full/No reload pending
	// Fill the channel
	m.listenerDataCh <- &listenerData{}

	f2, err := os.CreateTemp(t.TempDir(), "test_fd_dropped")
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		m.handleFDTransfer([]*os.File{f2}, []string{"key"})
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(100 * time.Millisecond):
		t.Fatal("handleFDTransfer blocked when channel full")
	}
	assertFilesClosed(t, []*os.File{f2})
}

func reportReady(m *Master, pid int) {
	m.handleControlMessage(nil, &ControlMessage{Type: MessageTypeReady, WorkerPID: pid})
}

// reloadEnv is a master whose workers are helper processes the test controls.
type reloadEnv struct {
	m *Master
	// started receives every worker the master spawns.
	started chan *exec.Cmd
	// onStart runs on the spawning goroutine right after a worker process starts.
	onStart func(cmd *exec.Cmd)
	// startErr, when set, decides whether the next spawn fails.
	startErr func() error
	// mode tells the workers spawned from now on how to behave.
	mode string
	all  []*exec.Cmd
	mu   sync.Mutex
}

// behave sets how the workers spawned from now on behave.
func (e *reloadEnv) behave(mode string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mode = mode
}

func (e *reloadEnv) setOnStart(f func(cmd *exec.Cmd)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onStart = f
}

func newReloadEnv(t *testing.T) *reloadEnv {
	t.Helper()

	env := &reloadEnv{
		mode: "HANG",
		m: NewMaster(&MasterOptions{
			KeepAlive: &KeepAliveOptions{InitialBackoff: 10 * time.Millisecond},
		}),
		started: make(chan *exec.Cmd, 32),
	}
	env.m.controlPlane = NewControlPlane(&ControlPlaneOptions{SocketPath: TempSocketPath(t, "reload.sock")})

	oldExec, oldStart := execCommandContext, startCommand
	execCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		env.mu.Lock()
		defer env.mu.Unlock()
		return fakeExecCommandContext(ctx, name, append(args, env.mode)...)
	}
	startCommand = func(cmd *exec.Cmd) error {
		env.mu.Lock()
		startErr := env.startErr
		env.mu.Unlock()
		if startErr != nil {
			if err := startErr(); err != nil {
				return err
			}
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		env.mu.Lock()
		env.all = append(env.all, cmd)
		onStart := env.onStart
		env.mu.Unlock()
		if onStart != nil {
			onStart(cmd)
		}
		env.started <- cmd
		return nil
	}

	t.Cleanup(func() {
		env.mu.Lock()
		all := env.all
		env.mu.Unlock()
		for _, cmd := range all {
			_ = cmd.Process.Kill()
			assert.Eventually(t, func() bool { return reaped(cmd.Process.Pid) }, 5*time.Second, 10*time.Millisecond)
		}
		execCommandContext, startCommand = oldExec, oldStart
	})

	return env
}

func (e *reloadEnv) setStartErr(f func() error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.startErr = f
}

// startOld spawns the worker that a reload replaces.
func (e *reloadEnv) startOld(t *testing.T) (*exec.Cmd, chan struct{}) {
	t.Helper()
	require.NoError(t, e.m.spawnAndWatch(context.Background()))
	return <-e.started, e.m.workerExitCh
}

func (e *reloadEnv) readyOnStart() {
	e.setOnStart(func(cmd *exec.Cmd) { reportReady(e.m, cmd.Process.Pid) })
}

func isClosed(ch <-chan struct{}) func() bool {
	return func() bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
}

// reaped reports whether the process has exited and been waited for.
func reaped(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func assertOldWorkerKept(t *testing.T, m *Master, old *exec.Cmd, oldExited chan struct{}) {
	t.Helper()
	assert.Equal(t, old.Process.Pid, m.WorkerPID())
	assert.Equal(t, oldExited, m.workerExitCh, "the old worker keeps its watcher")
	assert.Equal(t, MasterStateRunning, m.State())
	assert.Never(t, isClosed(oldExited), 300*time.Millisecond, 10*time.Millisecond, "old worker was stopped")
}

func TestMaster_Reload_NewWorkerExitsBeforeReady(t *testing.T) {
	for _, code := range []string{"3", "0"} {
		t.Run("exit code "+code, func(t *testing.T) {
			env := newReloadEnv(t)
			old, oldExited := env.startOld(t)
			env.m.keepAlive.RecordRestart()
			// Far longer than the wait below, so only the exit can end the reload.
			env.m.readyTimeout = time.Hour
			env.behave("EXIT=" + code)

			done := make(chan error, 1)
			go func() { done <- env.m.handleReload(context.Background()) }()

			var err error
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("reload did not fail when the new worker exited")
			}

			newCmd := <-env.started
			require.Error(t, err)
			assert.Contains(t, err.Error(), "exit status "+code)
			assert.Contains(t, err.Error(), fmt.Sprintf("old worker (pid %d) keeps serving", old.Process.Pid))
			assert.Contains(t, err.Error(), "files on disk are still the rejected ones")
			assert.True(t, reaped(newCmd.Process.Pid), "new worker was not reaped")
			assert.Equal(t, 1, env.m.keepAlive.RestartsInLastMinute(), "a failed reload must not reset keepalive")
			assertOldWorkerKept(t, env.m, old, oldExited)
		})
	}
}

func TestMaster_Reload_NewWorkerNotReady(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ignoring")
	for name, args := range map[string]string{
		"stops on SIGTERM": "HANG",
		"ignores SIGTERM":  "IGNORE_TERM=" + marker,
	} {
		t.Run(name, func(t *testing.T) {
			env := newReloadEnv(t)
			old, oldExited := env.startOld(t)
			env.m.readyTimeout = 2 * time.Second
			env.m.stopTimeout = 200 * time.Millisecond
			env.behave(args)

			err := env.m.handleReload(context.Background())

			newCmd := <-env.started
			require.Error(t, err)
			assert.Contains(t, err.Error(), "was not ready within 2s")
			assert.True(t, reaped(newCmd.Process.Pid), "the rejected worker is still there")
			assertOldWorkerKept(t, env.m, old, oldExited)
		})
	}
}

func TestMaster_Reload_SucceedsAfterFailure(t *testing.T) {
	env := newReloadEnv(t)
	old, oldExited := env.startOld(t)
	env.m.keepAlive.RecordRestart()
	env.m.readyTimeout = 10 * time.Second

	env.behave("EXIT=1")
	require.Error(t, env.m.handleReload(context.Background()))
	<-env.started

	env.behave("HANG")
	env.readyOnStart()
	require.NoError(t, env.m.handleReload(context.Background()))
	newCmd := <-env.started

	assert.Equal(t, newCmd.Process.Pid, env.m.WorkerPID())
	assert.NotEqual(t, old.Process.Pid, env.m.WorkerPID())
	assert.Equal(t, 0, env.m.keepAlive.RestartsInLastMinute())
	assert.Eventually(t, isClosed(oldExited), 5*time.Second, 10*time.Millisecond, "old worker was not stopped")
}

func TestMaster_Reload_ReadySignalOfAnotherWorker(t *testing.T) {
	t.Run("is not the new worker's", func(t *testing.T) {
		env := newReloadEnv(t)
		old, oldExited := env.startOld(t)
		env.m.readyTimeout = time.Second

		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				reportReady(env.m, old.Process.Pid)
				select {
				case <-stop:
					return
				case <-ticker.C:
				}
			}
		})

		err := env.m.handleReload(context.Background())
		close(stop)
		wg.Wait()

		require.Error(t, err)
		assertOldWorkerKept(t, env.m, old, oldExited)
	})

	t.Run("left over does not hide the new worker's", func(t *testing.T) {
		env := newReloadEnv(t)
		old, _ := env.startOld(t)
		env.m.readyTimeout = 10 * time.Second
		reportReady(env.m, old.Process.Pid)
		env.setOnStart(func(cmd *exec.Cmd) {
			reportReady(env.m, old.Process.Pid)
			reportReady(env.m, cmd.Process.Pid)
		})

		require.NoError(t, env.m.handleReload(context.Background()))
		assert.Equal(t, (<-env.started).Process.Pid, env.m.WorkerPID())
	})
}

func TestMaster_WaitReady_ExitedWorkerIsNotReady(t *testing.T) {
	m := NewMaster(nil)
	exited := make(chan struct{})
	reportReady(m, 123)
	close(exited)

	assert.ErrorIs(t, m.waitReady(123, exited), errWorkerExited)
}

func TestMaster_Reload_ReadyThenExitedIsAFailure(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	old, oldExited := env.startOld(t)
	env.m.readyTimeout = 10 * time.Second
	env.readyOnStart()
	// The new worker dies after its ready report was accepted and before it takes over.
	logs.onMessage("new worker is ready", func() {
		env.mu.Lock()
		newWorker := env.all[len(env.all)-1]
		env.mu.Unlock()
		require.NoError(t, newWorker.Process.Kill())
		assert.Eventually(t, logs.has("worker exited"), 5*time.Second, time.Millisecond)
	})

	err := env.m.handleReload(context.Background())

	require.ErrorContains(t, err, "exited before it was ready")
	assertOldWorkerKept(t, env.m, old, oldExited)
	assert.False(t, logs.has("hot reload completed")())
}

// logRecorder keeps the messages logged while it is the default handler.
type logRecorder struct {
	messages []string
	// on runs on the logging goroutine when its message is logged.
	on map[string]func()
	mu sync.Mutex
}

func (r *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *logRecorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *logRecorder) WithGroup(string) slog.Handler            { return r }

func (r *logRecorder) Handle(_ context.Context, record slog.Record) error {
	r.mu.Lock()
	r.messages = append(r.messages, record.Message)
	hook := r.on[record.Message]
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

func (r *logRecorder) onMessage(message string, f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.on = map[string]func(){message: f}
}

func (r *logRecorder) has(message string) func() bool {
	return func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return slices.Contains(r.messages, message)
	}
}

func recordLogs(t *testing.T) *logRecorder {
	t.Helper()
	recorder := &logRecorder{}
	previous := slog.Default()
	slog.SetDefault(slog.New(recorder))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return recorder
}

// run starts the master loop and returns once it handles signals, with the first worker ready.
func (e *reloadEnv) run(t *testing.T, logs *logRecorder) (*exec.Cmd, <-chan error) {
	t.Helper()

	// Keeps a signal sent to this process from ending it, whatever the master is doing.
	guard := make(chan os.Signal, 16)
	signal.Notify(guard, syscall.SIGHUP, syscall.SIGTERM)

	e.readyOnStart()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		done <- e.m.Run(ctx)
	}()
	t.Cleanup(func() {
		_ = e.m.Shutdown(context.Background())
		cancel()
		<-stopped
		signal.Stop(guard)
	})

	old := <-e.started
	require.Eventually(t, logs.has("initial worker is ready"), 5*time.Second, 10*time.Millisecond)
	e.setOnStart(nil)

	return old, done
}

func hangUpSelf(t *testing.T) {
	t.Helper()
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGHUP))
}

func nextStarted(t *testing.T, env *reloadEnv) *exec.Cmd {
	t.Helper()
	select {
	case cmd := <-env.started:
		return cmd
	case <-time.After(10 * time.Second):
		t.Fatal("no worker was spawned")
		return nil
	}
}

func TestMaster_Run_FailedReloadIsLogged(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	env.m.readyTimeout = 10 * time.Second
	old, _ := env.run(t, logs)

	env.behave("EXIT=1")
	hangUpSelf(t)

	require.Eventually(t, logs.has("hot reload failed"), 5*time.Second, 10*time.Millisecond)
	assert.False(t, logs.has("hot reload completed")())
	assert.Equal(t, old.Process.Pid, env.m.WorkerPID())
}

func TestMaster_Run_OldWorkerExitsDuringReload(t *testing.T) {
	// dieThen ends the old worker while the reload is waiting and then decides what the new one does.
	dieThen := func(t *testing.T, env *reloadEnv, old *exec.Cmd, next func(cmd *exec.Cmd)) {
		t.Helper()
		env.setOnStart(func(cmd *exec.Cmd) {
			env.readyOnStart()
			env.behave("HANG")
			_ = old.Process.Kill()
			// The reload runs on the master loop, the only writer of the current worker's channel.
			select {
			case <-env.m.workerExitCh:
			case <-time.After(5 * time.Second):
				t.Error("the old worker's exit was not published")
			}
			next(cmd)
		})
	}

	t.Run("new worker succeeds, no restart", func(t *testing.T) {
		logs := recordLogs(t)
		env := newReloadEnv(t)
		env.m.readyTimeout = 2 * time.Second
		old, _ := env.run(t, logs)
		dieThen(t, env, old, func(cmd *exec.Cmd) { reportReady(env.m, cmd.Process.Pid) })

		hangUpSelf(t)
		replacement := nextStarted(t, env)
		require.Eventually(t, logs.has("hot reload completed"), 5*time.Second, 10*time.Millisecond)

		assert.Never(t, func() bool { return len(env.started) > 0 }, 500*time.Millisecond, 10*time.Millisecond,
			"a second worker was spawned")
		assert.Equal(t, replacement.Process.Pid, env.m.WorkerPID())
	})

	t.Run("new worker fails, old worker is restarted", func(t *testing.T) {
		logs := recordLogs(t)
		env := newReloadEnv(t)
		env.m.readyTimeout = 10 * time.Second
		old, _ := env.run(t, logs)
		dieThen(t, env, old, func(cmd *exec.Cmd) { _ = cmd.Process.Kill() })

		hangUpSelf(t)
		rejected := nextStarted(t, env)
		restarted := nextStarted(t, env)

		require.Eventually(t, func() bool { return env.m.WorkerPID() == restarted.Process.Pid },
			5*time.Second, 10*time.Millisecond)
		assert.NotEqual(t, rejected.Process.Pid, restarted.Process.Pid)
		assert.True(t, logs.has("hot reload failed")())
	})
}

func TestMaster_Run_NewWorkerExitsAfterPromotion(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	env.m.readyTimeout = 10 * time.Second
	env.run(t, logs)
	env.readyOnStart()

	hangUpSelf(t)
	promoted := nextStarted(t, env)
	require.Eventually(t, logs.has("hot reload completed"), 5*time.Second, 10*time.Millisecond)
	require.NoError(t, promoted.Process.Kill())

	restarted := nextStarted(t, env)
	require.Eventually(t, func() bool { return env.m.WorkerPID() == restarted.Process.Pid },
		5*time.Second, 10*time.Millisecond)
}

func TestMaster_Run_ShutdownSignalDuringReload(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	env.m.readyTimeout = 10 * time.Second
	_, done := env.run(t, logs)

	env.setOnStart(func(cmd *exec.Cmd) {
		env.readyOnStart()
		// The master loop is busy here: both signals have to wait for it. A channel registered now sees only them.
		delivered := make(chan os.Signal, 16)
		signal.Notify(delivered, syscall.SIGHUP, syscall.SIGTERM)
		defer signal.Stop(delivered)
		for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
			if e := syscall.Kill(os.Getpid(), sig); e != nil {
				t.Errorf("failed to send %s: %v", sig, e)
				return
			}
			// Delivered here means delivered to the master's channel too, or dropped by it.
			assert.Equal(t, sig, <-delivered)
		}
		reportReady(env.m, cmd.Process.Pid)
	})

	hangUpSelf(t)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the SIGTERM sent during the reload was lost")
	}
}

func TestMaster_Run_RestartSpawnFailsOnce(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	old, done := env.run(t, logs)
	var attempts atomic.Int32
	env.setStartErr(func() error {
		if attempts.Add(1) == 1 {
			return errors.New("no more processes")
		}
		return nil
	})

	require.NoError(t, old.Process.Kill())

	restarted := nextStarted(t, env)
	require.Eventually(t, func() bool { return env.m.WorkerPID() == restarted.Process.Pid },
		5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int32(2), attempts.Load())
	assert.Empty(t, done)
}

func TestMaster_Run_RestartSpawnAlwaysFails(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	old, done := env.run(t, logs)
	var attempts atomic.Int32
	env.setStartErr(func() error {
		attempts.Add(1)
		return errors.New("no more processes")
	})

	require.NoError(t, old.Process.Kill())

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrRestartLimitExceeded)
	case <-time.After(10 * time.Second):
		t.Fatal("the master stayed up without a worker")
	}
	assert.Equal(t, int32(defaultMaxRestartsPerMinute), attempts.Load())
}

func TestMaster_Run_ShutdownSignalDuringRestartBackoff(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	env.m.keepAlive = NewKeepAlive(&KeepAliveOptions{InitialBackoff: time.Hour, MaxBackoff: time.Hour})
	old, done := env.run(t, logs)

	require.NoError(t, old.Process.Kill())
	require.Eventually(t, logs.has("worker exited unexpectedly, restarting"), 5*time.Second, 10*time.Millisecond)
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the SIGTERM waited for the backoff")
	}
}

func TestMaster_Run_ReloadDuringRestartBackoff(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	env.m.keepAlive = NewKeepAlive(&KeepAliveOptions{InitialBackoff: 2 * time.Second})
	env.m.readyTimeout = 10 * time.Second
	old, _ := env.run(t, logs)
	env.readyOnStart()

	require.NoError(t, old.Process.Kill())
	require.Eventually(t, logs.has("worker exited unexpectedly, restarting"), 5*time.Second, 10*time.Millisecond)
	hangUpSelf(t)

	replacement := nextStarted(t, env)
	require.Eventually(t, logs.has("hot reload completed"), 1500*time.Millisecond, 10*time.Millisecond,
		"the reload waited for the backoff")
	assert.Never(t, func() bool { return len(env.started) > 0 }, 3*time.Second, 10*time.Millisecond,
		"the pending restart spawned a second worker")
	assert.Equal(t, replacement.Process.Pid, env.m.WorkerPID())
}

func TestMaster_Run_InitialWorkerExits(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	// Far longer than the waits below, so only the exit can end the wait for the first worker.
	env.m.readyTimeout = time.Hour
	env.behave("EXIT=1")
	env.setOnStart(func(*exec.Cmd) { env.behave("HANG") })

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = env.m.Run(ctx)
	}()
	t.Cleanup(func() {
		_ = env.m.Shutdown(context.Background())
		cancel()
		<-stopped
	})

	first := nextStarted(t, env)
	restarted := nextStarted(t, env)

	require.Eventually(t, func() bool { return env.m.WorkerPID() == restarted.Process.Pid },
		5*time.Second, 10*time.Millisecond)
	assert.NotEqual(t, first.Process.Pid, restarted.Process.Pid)
	assert.True(t, logs.has("initial worker exited before it was ready")())
	assert.False(t, logs.has("initial worker is ready")())
}

func TestMaster_Run_ForwardsSIGUSR1ToWorker(t *testing.T) {
	logs := recordLogs(t)
	env := newReloadEnv(t)
	marker := filepath.Join(t.TempDir(), "usr1")
	env.behave("USR1=" + marker)
	env.run(t, logs)
	exists := func(path string) func() bool {
		return func() bool {
			_, err := os.Stat(path)
			return err == nil
		}
	}
	// Before the worker listens, the signal would end it.
	require.Eventually(t, exists(marker+".listening"), 5*time.Second, 10*time.Millisecond)

	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGUSR1))

	assert.Eventually(t, exists(marker), 5*time.Second, 10*time.Millisecond, "the worker did not get SIGUSR1")
}

func TestMaster_Reload_ErrorWhenOldWorkerExitedToo(t *testing.T) {
	env := newReloadEnv(t)
	old, oldExited := env.startOld(t)
	require.NoError(t, old.Process.Kill())
	require.Eventually(t, isClosed(oldExited), 5*time.Second, 10*time.Millisecond)
	env.behave("EXIT=1")

	err := env.m.handleReload(context.Background())

	require.ErrorContains(t, err, fmt.Sprintf(
		"old worker (pid %d) has exited and will be restarted from the configuration files on disk", old.Process.Pid))
	assert.NotContains(t, err.Error(), "keeps serving")
}

// fdSender answers the master's FD request the way a worker does.
type fdSender struct {
	send func() error
}

func (s fdSender) HandleFDRequest() error { return s.send() }

// connectOldWorker connects a control plane client that answers for the old worker with the given files.
func (e *reloadEnv) connectOldWorker(t *testing.T, pid int, files func() []*os.File) {
	t.Helper()

	e.m.controlPlane.SetMessageHandler(e.m.handleControlMessage)
	e.m.controlPlane.SetFDHandler(e.m.handleFDTransfer)
	require.NoError(t, e.m.controlPlane.Listen())
	t.Cleanup(func() { _ = e.m.controlPlane.Close() })
	go func() { _ = e.m.controlPlane.Accept(t.Context()) }()

	wcp := NewWorkerControlPlane(e.m.controlPlane.SocketPath())
	wcp.pid = pid
	require.NoError(t, wcp.Connect())
	t.Cleanup(func() { _ = wcp.Close() })
	require.NoError(t, wcp.Register())
	require.Eventually(t, func() bool {
		e.m.controlPlane.mu.RLock()
		defer e.m.controlPlane.mu.RUnlock()
		return e.m.controlPlane.conns[pid] != nil
	}, 5*time.Second, 10*time.Millisecond)

	go func() {
		_ = wcp.Start(context.Background(), fdSender{send: func() error {
			sent := files()
			keys := make([]string, len(sent))
			for i := range sent {
				keys[i] = "key" + strconv.Itoa(i)
			}
			return wcp.SendFDs(sent, keys)
		}})
	}()
}

func tempFiles(t *testing.T, n int) []*os.File {
	t.Helper()
	files := make([]*os.File, n)
	for i := range files {
		f, err := os.CreateTemp(t.TempDir(), "fd")
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })
		files[i] = f
	}
	return files
}

func assertFilesClosed(t *testing.T, files []*os.File) {
	t.Helper()
	for _, f := range files {
		_, err := f.Stat()
		assert.ErrorIs(t, err, os.ErrClosed)
	}
}

func TestMaster_Reload_ListenerFDs(t *testing.T) {
	setup := func(t *testing.T) (*reloadEnv, *exec.Cmd) {
		t.Helper()
		env := newReloadEnv(t)
		old, _ := env.startOld(t)
		env.m.readyTimeout = 10 * time.Second
		env.behave("EXIT=1")
		return env, old
	}

	t.Run("a received set replaces the stored one and closes it", func(t *testing.T) {
		env, old := setup(t)
		sent := tempFiles(t, 2)
		env.connectOldWorker(t, old.Process.Pid, func() []*os.File { return sent })
		stored := tempFiles(t, 1)
		env.m.listenerFDs, env.m.listenerKeys = stored, []string{"stored"}

		require.Error(t, env.m.handleReload(context.Background()))

		assert.Equal(t, []string{"key0", "key1"}, env.m.listenerKeys)
		assert.Len(t, env.m.listenerFDs, 2)
		assert.Equal(t, env.m.listenerFDs, (<-env.started).ExtraFiles)
		assertFilesClosed(t, stored)
	})

	for name, connect := range map[string]func(*testing.T, *reloadEnv, int){
		"the request fails": func(*testing.T, *reloadEnv, int) {},
		"the old worker sends none": func(t *testing.T, env *reloadEnv, pid int) {
			t.Helper()
			env.connectOldWorker(t, pid, func() []*os.File { return nil })
		},
	} {
		t.Run("the stored set is kept and passed on when "+name, func(t *testing.T) {
			env, old := setup(t)
			connect(t, env, old.Process.Pid)
			stored := tempFiles(t, 1)
			env.m.listenerFDs, env.m.listenerKeys = stored, []string{"stored"}

			require.Error(t, env.m.handleReload(context.Background()))

			assert.Equal(t, stored, env.m.listenerFDs)
			assert.Equal(t, []string{"stored"}, env.m.listenerKeys)
			assert.Equal(t, stored, (<-env.started).ExtraFiles)
			_, err := stored[0].Stat()
			assert.NoError(t, err)
		})
	}

	t.Run("a set that arrived late is closed", func(t *testing.T) {
		env, _ := setup(t)
		late := tempFiles(t, 1)
		env.m.listenerDataCh <- &listenerData{fds: late, keys: []string{"late"}}

		require.Error(t, env.m.handleReload(context.Background()))

		assertFilesClosed(t, late)
	})

	t.Run("failed reloads do not add descriptors", func(t *testing.T) {
		env, old := setup(t)
		sent := tempFiles(t, 2)
		env.connectOldWorker(t, old.Process.Pid, func() []*os.File { return sent })
		open := func() int {
			entries, err := os.ReadDir("/proc/self/fd")
			require.NoError(t, err)
			return len(entries)
		}

		require.Error(t, env.m.handleReload(context.Background()))
		baseline := 0
		// Two equal readings mean the transfer connection of the first reload is gone.
		require.Eventually(t, func() bool {
			previous := baseline
			baseline = open()
			return previous == baseline
		}, 5*time.Second, 50*time.Millisecond)

		for range 5 {
			require.Error(t, env.m.handleReload(context.Background()))
		}

		assert.Eventually(t, func() bool { return open() <= baseline }, 5*time.Second, 50*time.Millisecond,
			"descriptors grew from %d", baseline)
	})
}
