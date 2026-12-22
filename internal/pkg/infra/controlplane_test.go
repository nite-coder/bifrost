package infra

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TempSocketPath(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	return filepath.Join(dir, name)
}

func TestNewControlPlane(t *testing.T) {
	t.Run("default options", func(t *testing.T) {
		cp := NewControlPlane(nil)
		assert.NotNil(t, cp)
		// On Linux it uses Abstract Namespace which starts with @ (or \0)
		// We can't easily assert the default random path without inspecting it, but it shouldn't be empty
		assert.NotEmpty(t, cp.SocketPath())
	})

	t.Run("custom socket path", func(t *testing.T) {
		path := TempSocketPath(t, "test.sock")
		opts := &ControlPlaneOptions{SocketPath: path}
		cp := NewControlPlane(opts)
		assert.Equal(t, path, cp.SocketPath())
	})
}

func TestControlPlane_Listen(t *testing.T) {
	t.Run("listen creates socket file", func(t *testing.T) {
		path := TempSocketPath(t, "listen.sock")

		cp := NewControlPlane(&ControlPlaneOptions{SocketPath: path})
		err := cp.Listen()
		require.NoError(t, err)
		defer cp.Close()

		// Verify file exists
		_, err = os.Stat(path)
		require.NoError(t, err)

		// Verify we can connect
		conn, err := net.Dial("unix", path)
		require.NoError(t, err)
		_ = conn.Close()
	})

	t.Run("listen cleans up existing socket", func(t *testing.T) {
		path := TempSocketPath(t, "cleanup.sock")

		// Create a dummy file
		err := os.WriteFile(path, []byte("dummy"), 0o600)
		require.NoError(t, err)

		cp := NewControlPlane(&ControlPlaneOptions{SocketPath: path})
		err = cp.Listen()
		require.NoError(t, err)
		defer cp.Close()

		// Should be a socket now
		fi, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.ModeSocket|0o600, fi.Mode()&os.ModeSocket|0o600) // approximate check
	})
}

func TestControlPlane_Connection(t *testing.T) {
	t.Run("connection and register", func(t *testing.T) {
		socketPath := TempSocketPath(t, "conn.sock")
		cp := NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})

		// Setup message handler
		msgCh := make(chan *ControlMessage, 1)
		cp.SetMessageHandler(func(_ net.Conn, msg *ControlMessage) {
			msgCh <- msg
		})

		require.NoError(t, cp.Listen())
		defer cp.Close()

		ctx := t.Context()

		// Accept connections in background
		go func() {
			_ = cp.Accept(ctx)
		}()

		// Wait for socket to be ready
		time.Sleep(100 * time.Millisecond)

		wcp := NewWorkerControlPlane(socketPath)
		err := wcp.Connect()
		require.NoError(t, err)
		defer wcp.Close()

		// Send Register
		err = wcp.Register()
		require.NoError(t, err)

		// Verify Master received it
		select {
		case msg := <-msgCh:
			assert.Equal(t, MessageTypeRegister, msg.Type)
			assert.Equal(t, os.Getpid(), msg.WorkerPID)
		case <-time.After(1 * time.Second):
			t.Fatal("timeout waiting for register message")
		}

		// Send NotifyReady
		err = wcp.NotifyReady()
		require.NoError(t, err)

		// Verify Master received it
		select {
		case msg := <-msgCh:
			assert.Equal(t, MessageTypeReady, msg.Type)
			assert.Equal(t, os.Getpid(), msg.WorkerPID)
		case <-time.After(1 * time.Second):
			t.Fatal("timeout waiting for ready message")
		}
	})
}

func TestControlPlane_SendReceiveFDs(t *testing.T) {
	// Create a pair of connected sockets to simulate transport

	socketPath := TempSocketPath(t, "fd.sock")
	cp := NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})

	// Channel to receive FDs
	fdCh := make(chan []*os.File, 1)
	cp.SetFDHandler(func(fds []*os.File, _ []string) {
		fdCh <- fds
	})

	require.NoError(t, cp.Listen())
	defer cp.Close()

	ctx := t.Context()

	go func() {
		_ = cp.Accept(ctx)
	}()

	// Connect worker
	wcp := NewWorkerControlPlane(socketPath)
	require.NoError(t, wcp.Connect())
	defer wcp.Close()

	// Prepare FDs to send (dummy)
	f1, err := os.CreateTemp(t.TempDir(), "f1")
	require.NoError(t, err)
	defer f1.Close()

	fds := []*os.File{f1}
	keys := []string{"test_key"}

	// Send FDs
	err = wcp.SendFDs(fds, keys)
	require.NoError(t, err)

	// Receive FDs
	select {
	case receivedFDs := <-fdCh:
		require.Len(t, receivedFDs, 1)
		_, err := receivedFDs[0].Stat()
		require.NoError(t, err)
		_ = receivedFDs[0].Close()
	case <-time.After(1 * time.Second):
		t.Fatal("timeout waiting for FDs")
	}
}

type mockFDHandler struct {
	called chan struct{}
}

func (m *mockFDHandler) HandleFDRequest() error {
	m.called <- struct{}{}
	return nil
}

func TestWorkerControlPlane_Start(t *testing.T) {
	// Setup Master
	socketPath := TempSocketPath(t, "worker_start.sock")
	cp := NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})
	require.NoError(t, cp.Listen())
	defer cp.Close()

	ctx := t.Context()

	go func() {
		_ = cp.Accept(ctx)
	}()

	// Setup Worker
	wcp := NewWorkerControlPlane(socketPath)
	require.NoError(t, wcp.Connect())
	defer wcp.Close()

	// Mock Signal
	signalCh := make(chan os.Signal, 1)
	wcp.signalFunc = func(_ int, sig os.Signal) error {
		signalCh <- sig
		return nil
	}

	// Mock FDHandler
	fdHandler := &mockFDHandler{called: make(chan struct{}, 1)}

	// Start Worker Loop
	errCh := make(chan error, 1)
	go func() {
		errCh <- wcp.Start(ctx, fdHandler)
	}()

	// Wait for connection to be registered in Master
	require.NoError(t, wcp.Register())
	time.Sleep(100 * time.Millisecond) // Allow master to process registration

	// Test 1: FD Request
	err := cp.SendMessage(wcp.pid, &ControlMessage{Type: MessageTypeFDRequest})
	require.NoError(t, err)

	select {
	case <-fdHandler.called:
		// Success
	case <-time.After(1 * time.Second):
		t.Fatal("FDHandler not called")
	}

	// Test 2: Shutdown
	err = cp.SendMessage(wcp.pid, &ControlMessage{Type: MessageTypeShutdown})
	require.NoError(t, err)

	select {
	case sig := <-signalCh:
		assert.Equal(t, syscall.SIGTERM, sig)
	case <-time.After(1 * time.Second):
		t.Fatal("Signal not received")
	}

	// Loop should exit nil
	// Note: Start loop returns nil when shutdown message is received
	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(1 * time.Second):
		t.Fatal("Start loop did not exit")
	}
}

// Sending a listener must leave the socket it shares with the accept loop non-blocking.
func TestWorkerControlPlane_SendFDs_KeepsListenerNonBlocking(t *testing.T) {
	socketPath := TempSocketPath(t, "nonblock.sock")
	cp := NewControlPlane(&ControlPlaneOptions{SocketPath: socketPath})
	received := make(chan []*os.File, 1)
	cp.SetFDHandler(func(fds []*os.File, _ []string) { received <- fds })
	require.NoError(t, cp.Listen())
	defer cp.Close()
	go func() { _ = cp.Accept(t.Context()) }()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	tcpListener, ok := listener.(*net.TCPListener)
	require.True(t, ok)
	file, err := tcpListener.File()
	require.NoError(t, err)
	defer file.Close()

	nonBlocking := func() bool {
		raw, e := tcpListener.SyscallConn()
		require.NoError(t, e)
		var flags int
		require.NoError(t, raw.Control(func(fd uintptr) {
			flags, e = unix.FcntlInt(fd, unix.F_GETFL, 0)
		}))
		require.NoError(t, e)
		return flags&unix.O_NONBLOCK != 0
	}
	require.True(t, nonBlocking())

	wcp := NewWorkerControlPlane(socketPath)
	require.NoError(t, wcp.SendFDs([]*os.File{file}, []string{"key"}))

	select {
	case fds := <-received:
		require.Len(t, fds, 1)
		_ = fds[0].Close()
	case <-time.After(5 * time.Second):
		t.Fatal("no FDs received")
	}
	assert.True(t, nonBlocking(), "the listener was left in blocking mode")
}
