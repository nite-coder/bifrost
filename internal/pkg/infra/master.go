package infra

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nite-coder/blackbear/pkg/cast"

	"github.com/nite-coder/bifrost/internal/pkg/safety"
	"github.com/nite-coder/bifrost/pkg/log"
)

const (
	defaultGracefulTimeout = 30 * time.Second
	readyWaitTimeout       = 30 * time.Second
	fdWaitTimeout          = 5 * time.Second
	workerStopTimeout      = 5 * time.Second
	// Room for the signals that arrive while the master loop is busy.
	signalBuffer = 4
)

// Allow mocking for tests.
var (
	lookupUser  = user.Lookup
	lookupGroup = user.LookupGroup
)

// execCommandContext allows mocking exec.CommandContext in tests.
var execCommandContext = exec.CommandContext

// startCommand allows mocking cmd.Start in tests.
var startCommand = func(cmd *exec.Cmd) error {
	return cmd.Start()
}

// EnvBifrostRole variable used to identify worker processes.
const EnvBifrostRole = "BIFROST_ROLE"

// RoleWorker is the value of BIFROST_ROLE for worker processes.
const RoleWorker = "worker"

// MasterState represents the current state of the Master process.
type MasterState int8

const (
	// MasterStateIdle indicates the master is idle and ready to spawn a worker.
	MasterStateIdle MasterState = iota
	// MasterStateRunning indicates the master has an active worker.
	MasterStateRunning
	// MasterStateReloading indicates a hot reload is in progress.
	MasterStateReloading
	// MasterStateShuttingDown indicates graceful shutdown is in progress.
	MasterStateShuttingDown
)

// String returns the string representation of MasterState.
func (s MasterState) String() string {
	switch s {
	case MasterStateIdle:
		return "idle"
	case MasterStateRunning:
		return "running"
	case MasterStateReloading:
		return "reloading"
	case MasterStateShuttingDown:
		return "shutting_down"
	default:
		return "unknown"
	}
}

// MasterOptions contains configuration for the Master process.
type MasterOptions struct {
	// ConfigPath is the path to the configuration file passed to Worker.
	ConfigPath string
	// Binary is the path to the executable (defaults to os.Args[0]).
	Binary string
	// Args are additional arguments passed to the Worker process.
	Args []string
	// GracefulTimeout is the maximum time to wait for Worker graceful shutdown.
	GracefulTimeout time.Duration
	// KeepAlive is the KeepAlive strategy configuration.
	KeepAlive *KeepAliveOptions
	// User to run worker as
	User string
	// Group to run worker as
	Group string
}

// Master manages the lifecycle of Worker processes.
// It provides PID stability for process managers (Systemd, Supervisor)
// and handles signal forwarding, hot reload, and worker monitoring.
type Master struct {
	options        *MasterOptions
	currentWorker  *exec.Cmd
	controlPlane   *ControlPlane
	keepAlive      *KeepAlive
	state          MasterState
	mu             sync.RWMutex
	stopCh         chan struct{}
	workerExitCh   chan struct{} // Closed once the current worker process has been waited for
	readyCh        chan struct{} // Wakes the waiter after readyPIDs changes
	readyPIDs      map[int]bool  // PIDs of the workers that reported ready
	listenerFDs    []*os.File    // Listener FDs passed to the next worker; owned by the master
	listenerKeys   []string      // Listener keys mapped to FDs
	listenerDataCh chan *listenerData
	readyTimeout   time.Duration // How long a reload waits for the new worker to report ready
	stopTimeout    time.Duration // How long a rejected worker has to exit before it is killed
}

// listenerData holds the FDs and their keys (addresses).
type listenerData struct {
	fds  []*os.File
	keys []string
}

// ErrMasterShuttingDown is returned when operations are attempted during shutdown.
var ErrMasterShuttingDown = errors.New("master is shutting down")

var (
	errWorkerExited   = errors.New("worker exited before it was ready")
	errWorkerNotReady = errors.New("worker did not report ready in time")
)

// NewMaster creates a new Master instance with the given options.
func NewMaster(opts *MasterOptions) *Master {
	if opts == nil {
		opts = &MasterOptions{}
	}
	if opts.Binary == "" {
		opts.Binary = os.Args[0]
	}
	if opts.GracefulTimeout <= 0 {
		opts.GracefulTimeout = defaultGracefulTimeout
	}

	return &Master{
		options:        opts,
		keepAlive:      NewKeepAlive(opts.KeepAlive),
		controlPlane:   NewControlPlane(nil),
		state:          MasterStateIdle,
		stopCh:         make(chan struct{}),
		readyPIDs:      make(map[int]bool),
		readyCh:        make(chan struct{}, 1),
		listenerDataCh: make(chan *listenerData, 1),
		readyTimeout:   readyWaitTimeout,
		stopTimeout:    workerStopTimeout,
	}
}

// Run starts the Master's main loop.
// It spawns the initial Worker and waits for signals:
//   - SIGHUP: triggers hot reload (spawn new Worker, gracefully stop old)
//   - SIGTERM/SIGINT: triggers graceful shutdown of Worker and Master
//
// This method blocks until shutdown is complete.
func (m *Master) Run(ctx context.Context) error {
	// Setup control plane
	err := m.controlPlane.Listen()
	if err != nil {
		return fmt.Errorf("failed to start control plane: %w", err)
	}
	defer m.controlPlane.Close()

	// Setup message handler
	m.controlPlane.SetMessageHandler(m.handleControlMessage)
	m.controlPlane.SetFDHandler(m.handleFDTransfer)

	// Start accepting control plane connections
	go safety.Go(ctx, func() {
		e := m.controlPlane.Accept(ctx)
		if e != nil && !errors.Is(e, context.Canceled) {
			slog.ErrorContext(ctx, "control plane accept loop exited", "error", e)
		}
	})

	// Spawn initial worker
	err = m.spawnAndWatch(ctx)
	if err != nil {
		return fmt.Errorf("failed to spawn initial worker: %w", err)
	}

	// Setup signal handling
	// Signals wait here while the loop runs a reload, and delivery to a full channel is dropped: a SIGTERM that
	// follows a SIGHUP during a reload must not be lost.
	sigCh := make(chan os.Signal, signalBuffer)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT, syscall.SIGUSR1)
	defer signal.Stop(sigCh)

	slog.InfoContext(ctx, "master started",
		"pid", os.Getpid(),
		"workerPID", m.WorkerPID(),
	)

	// Wait for worker to be ready
	m.mu.RLock()
	initialExited := m.workerExitCh
	m.mu.RUnlock()
	err = m.waitReady(m.WorkerPID(), initialExited)
	switch {
	case err == nil:
		slog.InfoContext(ctx, "initial worker is ready")
	case errors.Is(err, errWorkerNotReady):
		slog.WarnContext(ctx, "initial worker ready timeout, proceeding anyway")
	case errors.Is(err, errWorkerExited):
		// The loop below takes up the exit and restarts the worker.
		slog.WarnContext(ctx, "initial worker exited before it was ready")
	default:
		// The master is shutting down.
	}

	// Notify systemd that service is ready (for Type=notify)
	// This is called after Worker is spawned and control plane is ready
	NotifySystemdReady()

	// The exit of the current worker that the loop has already handled, and the end of the backoff before its
	// replacement. The backoff is waited out in the loop, so that signals are served meanwhile.
	var handledExit chan struct{}
	var restart <-chan time.Time

	for {
		// Only the current worker is watched: the exit of a replaced or rejected worker needs no action.
		m.mu.RLock()
		exited := m.workerExitCh
		m.mu.RUnlock()
		if exited == handledExit {
			exited = nil
		}

		select {
		case <-ctx.Done():
			return m.Shutdown(ctx)

		case <-m.stopCh:
			return nil

		case sig := <-sigCh:
			switch sig {
			case syscall.SIGHUP:
				slog.Log(ctx, log.LevelNotice, "received SIGHUP, triggering hot reload")
				err := m.handleReload(ctx)
				if err != nil {
					slog.ErrorContext(ctx, "hot reload failed", "error", err)
				}

			case syscall.SIGTERM, syscall.SIGINT:
				slog.InfoContext(ctx, "received shutdown signal", "signal", sig)
				return m.Shutdown(ctx)

			case syscall.SIGUSR1:
				slog.InfoContext(ctx, "received SIGUSR1, forwarding to worker for log rotation")
				// Note: Master's own log rotation is handled automatically by pkg/log
				// which also listens for SIGUSR1 in a background goroutine.
				m.mu.RLock()
				worker := m.currentWorker
				m.mu.RUnlock()

				if worker != nil && worker.Process != nil {
					err := worker.Process.Signal(syscall.SIGUSR1)
					if err != nil {
						slog.ErrorContext(
							ctx,
							"failed to forward SIGUSR1 to worker",
							"error",
							err,
							"workerPID",
							worker.Process.Pid,
						)
					}
				}
			default:
				// Ignore other signals
			}

		case <-exited:
			handledExit = exited
			if m.State() == MasterStateShuttingDown {
				continue
			}

			shouldRestart, backoff, err := m.keepAlive.ShouldRestart()
			if err != nil {
				slog.ErrorContext(ctx, "restart limit exceeded, master exiting", "error", err)
				return err
			}

			if shouldRestart {
				slog.WarnContext(ctx, "worker exited unexpectedly, restarting",
					"backoff", backoff,
				)
				m.keepAlive.RecordRestart()
				restart = time.After(backoff)
			}

		case <-restart:
			restart = nil
			m.mu.RLock()
			replaced := m.workerExitCh != handledExit
			m.mu.RUnlock()
			// A reload may have installed a worker during the backoff.
			if replaced || m.State() == MasterStateShuttingDown {
				continue
			}

			err := m.spawnAndWatch(ctx)
			if err != nil {
				slog.ErrorContext(ctx, "failed to restart worker", "error", err)
				// The exit counts as handled only once a new worker is installed: take it up again.
				handledExit = nil
			}
		}
	}
}

// Shutdown gracefully stops the Master and its Worker.
func (m *Master) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if m.state == MasterStateShuttingDown {
		m.mu.Unlock()
		return nil
	}
	m.state = MasterStateShuttingDown
	m.mu.Unlock()

	slog.InfoContext(ctx, "master shutting down")

	// Send SIGTERM to worker
	if m.currentWorker != nil && m.currentWorker.Process != nil {
		err := m.currentWorker.Process.Signal(syscall.SIGTERM)
		if err != nil {
			if !errors.Is(err, os.ErrProcessDone) {
				slog.ErrorContext(ctx, "failed to send SIGTERM to worker", "error", err)
			}
		}

		// Wait for worker to exit with timeout
		// We use workerExitCh to wait since watchWorker owns the Wait() call
		done := m.workerExitCh

		select {
		case <-done:
			slog.InfoContext(ctx, "worker exited gracefully")
		case <-time.After(m.options.GracefulTimeout):
			slog.WarnContext(ctx, "worker graceful timeout exceeded, sending SIGKILL")
			_ = m.currentWorker.Process.Kill()
		}
	}

	close(m.stopCh)
	return nil
}

// State returns the current state of the Master.
func (m *Master) State() MasterState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state
}

// WorkerPID returns the PID of the current Worker process.
// Returns 0 if no Worker is running.
func (m *Master) WorkerPID() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.currentWorker == nil || m.currentWorker.Process == nil {
		return 0
	}
	return m.currentWorker.Process.Pid
}

// ControlPlane returns the control plane instance.
func (m *Master) ControlPlane() *ControlPlane {
	return m.controlPlane
}

// spawnAndWatch spawns a new worker and makes it the current one.
func (m *Master) spawnAndWatch(ctx context.Context) error {
	cmd, exited, err := m.startWorker(ctx)
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.currentWorker = cmd
	m.workerExitCh = exited
	m.state = MasterStateRunning
	m.mu.Unlock()

	return nil
}

// startWorker spawns a worker with the stored listener FDs and waits for it in the background. The returned channel
// is closed once the process has been waited for; cmd.ProcessState is set from then on.
func (m *Master) startWorker(ctx context.Context) (*exec.Cmd, chan struct{}, error) {
	cmd, err := m.spawnWorker(ctx, m.listenerFDs, m.listenerKeys)
	if err != nil {
		return nil, nil, err
	}

	exited := make(chan struct{})
	go safety.Go(ctx, func() {
		m.watchWorker(cmd, exited)
	})

	return cmd, exited, nil
}

// waitReady blocks until the worker with the given PID reports ready. exited may be nil.
func (m *Master) waitReady(pid int, exited <-chan struct{}) error {
	timeout := time.NewTimer(m.readyTimeout)
	defer timeout.Stop()

	for {
		m.mu.RLock()
		ready := m.readyPIDs[pid]
		m.mu.RUnlock()
		if ready {
			// A worker that has already exited is not ready, whatever it reported.
			select {
			case <-exited:
				return errWorkerExited
			default:
				return nil
			}
		}

		select {
		case <-m.readyCh:
		case <-exited:
			return errWorkerExited
		case <-m.stopCh:
			return ErrMasterShuttingDown
		case <-timeout.C:
			return errWorkerNotReady
		}
	}
}

// stopWorker ends a worker that will not be used and returns once it has been waited for.
func (m *Master) stopWorker(ctx context.Context, cmd *exec.Cmd, exited <-chan struct{}) {
	select {
	case <-exited:
		return
	default:
	}

	err := cmd.Process.Signal(syscall.SIGTERM)
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		slog.ErrorContext(ctx, "failed to send SIGTERM to worker", "error", err, "workerPID", cmd.Process.Pid)
	}

	select {
	case <-exited:
	case <-time.After(m.stopTimeout):
		slog.WarnContext(ctx, "worker did not stop, sending SIGKILL", "workerPID", cmd.Process.Pid)
		_ = cmd.Process.Kill()
		<-exited
	}
}

// spawnWorker starts a new Worker process with inherited file descriptors and keys.
func (m *Master) spawnWorker(ctx context.Context, extraFiles []*os.File, keys []string) (*exec.Cmd, error) {
	args := m.options.Args
	if m.options.ConfigPath != "" {
		args = append([]string{"-c", m.options.ConfigPath}, args...)
	}

	cmd := execCommandContext(ctx, m.options.Binary, args...)

	// Handle User/Group switching
	if m.options.User != "" || m.options.Group != "" {
		sysProcAttr := &syscall.SysProcAttr{}
		if cmd.SysProcAttr != nil {
			sysProcAttr = cmd.SysProcAttr
		}

		uid, err := cast.ToUint32(os.Getuid())
		if err != nil {
			return nil, fmt.Errorf("failed to cast uid: %w", err)
		}
		gid, err := cast.ToUint32(os.Getgid())
		if err != nil {
			return nil, fmt.Errorf("failed to cast gid: %w", err)
		}
		foundUser := false

		if m.options.User != "" {
			u, err := lookupUser(m.options.User)
			if err != nil {
				return nil, fmt.Errorf("failed to lookup user '%s': %w", m.options.User, err)
			}
			u64, err := strconv.ParseUint(u.Uid, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("failed to parse uid '%s': %w", u.Uid, err)
			}
			uid = uint32(u64)

			// If group is not specified, use user's primary group
			if m.options.Group == "" {
				g64, err := strconv.ParseUint(u.Gid, 10, 32)
				if err != nil {
					return nil, fmt.Errorf("failed to parse gid '%s': %w", u.Gid, err)
				}
				gid = uint32(g64)
			}
			foundUser = true
		}

		if m.options.Group != "" {
			g, err := lookupGroup(m.options.Group)
			if err != nil {
				return nil, fmt.Errorf("failed to lookup group '%s': %w", m.options.Group, err)
			}
			g64, err := strconv.ParseUint(g.Gid, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("failed to parse gid '%s': %w", g.Gid, err)
			}
			gid = uint32(g64)
		}

		// Only set Credential if something actually changed from current process
		// or if we explicitly found a user (even if UID matches, might want to enforce)
		if foundUser || m.options.Group != "" {
			sysProcAttr.Credential = &syscall.Credential{
				Uid: uid,
				Gid: gid,
			}
			cmd.SysProcAttr = sysProcAttr
			slog.InfoContext(ctx, "configured worker credentials", "uid", uid, "gid", gid)
		}
	}

	// Set worker role via environment variable
	// Note: Socket path is base64 encoded because Abstract Namespace contains NUL byte
	socketPathEncoded := base64.StdEncoding.EncodeToString([]byte(m.controlPlane.SocketPath()))

	// If Env is nil, use current environment.
	// This ensures we respect any Env set by mock execCommandContext while defaulting to system env.
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}

	cmd.Env = append(cmd.Env,
		EnvBifrostRole+"="+RoleWorker,
		"BIFROST_CONTROL_SOCKET="+socketPathEncoded,
	)

	// Inherit stdout/stderr from Master (for log aggregation)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Set extra file descriptors for listener inheritance
	if len(extraFiles) > 0 {
		cmd.ExtraFiles = extraFiles

		// Set environment variable to notify child about inherited FDs
		// (Used by internal/pkg/runtime/worker_fd.go)

		// Keys must be base64 encoded for safety (Abstract Namespace or special chars)
		encodedKeys := base64.StdEncoding.EncodeToString([]byte(strings.Join(keys, ",")))

		cmd.Env = append(cmd.Env,
			"UPGRADE=1",
			"BIFROST_LISTENER_KEYS"+"="+encodedKeys,
			"BIFROST_FD_COUNT"+"="+strconv.Itoa(len(extraFiles)),
		)
	}

	err := startCommand(cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to start worker: %w", err)
	}

	slog.DebugContext(ctx, "spawned new worker",
		"workerPID", cmd.Process.Pid,
		"extraFiles", len(extraFiles),
		"keys", keys,
	)

	return cmd, nil
}

// watchWorker waits for a Worker process. It is the only caller of Wait for that process.
func (m *Master) watchWorker(cmd *exec.Cmd, exitCh chan struct{}) {
	// Disable signal forwarding to this child
	// We handle signals manually in Master and forward them if needed
	// (Actually exec.Cmd doesn't automatically forward signals unless we utilize specific SysProcAttr)

	err := cmd.Wait()
	// Closed before anything else: until then a reload takes this worker for a live one.
	close(exitCh)

	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	slog.Info("worker exited",
		"pid", cmd.Process.Pid,
		"exitCode", exitCode,
		"error", err,
	)
}

// handleReload performs the hot reload sequence:
//  1. Request FDs from current Worker via ControlPlane
//  2. Spawn new Worker with FDs
//  3. Wait for new Worker ready signal
//  4. Send SIGTERM to old Worker
//
// The old Worker is stopped only after the new one has reported ready. Otherwise the new one is stopped, the old one
// stays current and an error is returned.
func (m *Master) handleReload(ctx context.Context) error {
	m.mu.Lock()
	if m.state != MasterStateRunning {
		m.mu.Unlock()
		return fmt.Errorf("cannot reload in state: %s", m.state)
	}
	m.state = MasterStateReloading
	oldWorker := m.currentWorker
	oldExited := m.workerExitCh
	oldWorkerPID := 0
	if oldWorker != nil && oldWorker.Process != nil {
		oldWorkerPID = oldWorker.Process.Pid
	}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		if m.state == MasterStateReloading {
			m.state = MasterStateRunning
		}
		m.mu.Unlock()
	}()

	slog.InfoContext(ctx, "starting hot reload", "oldWorkerPID", oldWorkerPID)

	// Step 1: Request FDs from old worker
	m.refreshListenerFDs(ctx, oldWorkerPID)

	// Step 2: Spawn new worker with FDs
	m.mu.Lock()
	clear(m.readyPIDs)
	m.mu.Unlock()

	newCmd, newExited, err := m.startWorker(ctx)
	if err != nil {
		return reloadError(fmt.Errorf("failed to spawn new worker: %w", err), oldWorkerPID, oldExited)
	}
	newWorkerPID := newCmd.Process.Pid

	// Step 3: Wait for new worker ready signal
	err = m.waitReady(newWorkerPID, newExited)
	if err != nil {
		m.stopWorker(ctx, newCmd, newExited)

		switch {
		case errors.Is(err, errWorkerExited):
			err = exitedBeforeReady(newCmd)
		case errors.Is(err, errWorkerNotReady):
			err = fmt.Errorf("new worker (pid %d) was not ready within %s", newWorkerPID, m.readyTimeout)
		default:
			// The master is shutting down, which the error already says.
		}
		return reloadError(err, oldWorkerPID, oldExited)
	}
	slog.InfoContext(ctx, "new worker is ready", "newWorkerPID", newWorkerPID)

	// Step 4: Update current worker and stop old one
	m.mu.Lock()
	if m.state == MasterStateShuttingDown {
		m.mu.Unlock()
		m.stopWorker(ctx, newCmd, newExited)
		return ErrMasterShuttingDown
	}
	select {
	case <-newExited:
		m.mu.Unlock()
		return reloadError(exitedBeforeReady(newCmd), oldWorkerPID, oldExited)
	default:
	}
	m.currentWorker = newCmd
	m.workerExitCh = newExited
	m.mu.Unlock()

	// Gracefully stop old worker
	if oldWorker != nil && oldWorker.Process != nil {
		slog.InfoContext(ctx, "stopping old worker", "oldWorkerPID", oldWorkerPID)
		err := oldWorker.Process.Signal(syscall.SIGTERM)
		if err != nil {
			if !errors.Is(err, os.ErrProcessDone) {
				slog.ErrorContext(ctx, "failed to send SIGTERM to old worker", "error", err)
			}
		}
	}

	// Reset keepalive on successful reload
	m.keepAlive.Reset()

	slog.Log(ctx, log.LevelNotice, "hot reload completed",
		"oldWorkerPID", oldWorkerPID,
		"newWorkerPID", newWorkerPID,
	)

	return nil
}

// refreshListenerFDs replaces the stored listener FDs with the current worker's. When that worker sends none, the
// stored set stays: it refers to the same sockets.
func (m *Master) refreshListenerFDs(ctx context.Context, workerPID int) {
	// A set that arrived after an earlier request timed out.
	select {
	case data := <-m.listenerDataCh:
		closeFiles(data.fds)
	default:
	}

	if workerPID > 0 {
		err := m.controlPlane.SendMessage(workerPID, &ControlMessage{
			Type: MessageTypeFDRequest,
		})
		if err != nil {
			slog.WarnContext(ctx, "failed to request FDs from old worker", "error", err)
		} else {
			// Wait for FDs via channel
			select {
			case data := <-m.listenerDataCh:
				if len(data.fds) > 0 {
					closeFiles(m.listenerFDs)
					m.listenerFDs = data.fds
					m.listenerKeys = data.keys
					return
				}
			case <-time.After(fdWaitTimeout):
				slog.WarnContext(ctx, "timeout waiting for FDs from old worker")
			}
		}
	}

	if len(m.listenerFDs) > 0 {
		slog.WarnContext(ctx, "no listener FDs from old worker, passing the stored ones", "keys", m.listenerKeys)
	}
}

// exitedBeforeReady describes a new worker that ended before it could take over. cmd must have been waited for.
func exitedBeforeReady(cmd *exec.Cmd) error {
	return fmt.Errorf("new worker (pid %d) exited before it was ready: %s", cmd.Process.Pid, cmd.ProcessState)
}

// reloadError adds to the cause of a failed reload what happens to the old worker.
func reloadError(cause error, oldWorkerPID int, oldExited <-chan struct{}) error {
	select {
	case <-oldExited:
		return fmt.Errorf(
			"%w; old worker (pid %d) has exited and will be restarted from the configuration files on disk",
			cause, oldWorkerPID,
		)
	default:
		return fmt.Errorf(
			"%w; old worker (pid %d) keeps serving the previous configuration; "+
				"the configuration files on disk are still the rejected ones",
			cause, oldWorkerPID,
		)
	}
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

// handleControlMessage handles messages from workers.
func (m *Master) handleControlMessage(_ net.Conn, msg *ControlMessage) {
	switch msg.Type {
	case MessageTypeRegister:
		slog.Debug("worker registered", "workerPID", msg.WorkerPID)

	case MessageTypeReady:
		slog.Info("worker ready", "workerPID", msg.WorkerPID)
		m.mu.Lock()
		m.readyPIDs[msg.WorkerPID] = true
		m.mu.Unlock()
		select {
		case m.readyCh <- struct{}{}:
		default:
		}

	case MessageTypeFDRequest, MessageTypeShutdown:
		// Not handled by master
	default:
		slog.Debug("master ignored message", "type", msg.Type)
	}
}

// handleFDTransfer handles transferred FDs from a worker.
func (m *Master) handleFDTransfer(fds []*os.File, keys []string) {
	select {
	case m.listenerDataCh <- &listenerData{fds: fds, keys: keys}:
	default:
		slog.Warn("received FDs but no reload in progress or channel full", "count", len(fds))
		closeFiles(fds)
	}
}

// IsWorker returns true if the current process is a worker.
func IsWorker() bool {
	return os.Getenv(EnvBifrostRole) == RoleWorker
}

// GetControlSocketPath returns the control socket path from environment.
// The path is base64 encoded to handle Abstract Namespace NUL bytes.
func GetControlSocketPath() string {
	encoded := os.Getenv("BIFROST_CONTROL_SOCKET")
	if encoded == "" {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(decoded)
}
