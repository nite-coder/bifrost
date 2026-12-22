package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"reflect"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	cgopool "github.com/cloudwego/gopkg/concurrency/gopool"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/cloudwego/netpoll"
	"github.com/nite-coder/blackbear/pkg/cast"
	"github.com/valyala/bytebufferpool"

	"github.com/nite-coder/bifrost/internal/pkg/safety"
	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/connector/redis"
	"github.com/nite-coder/bifrost/pkg/log"
)

var (
	defaultBifrost      = &atomic.Value{}
	spaceByte           = []byte{byte(' ')}
	defaultTrustedCIDRs = []*net.IPNet{
		{ // 0.0.0.0/0 (IPv4)
			IP:   net.IP{0x0, 0x0, 0x0, 0x0},
			Mask: net.IPMask{0x0, 0x0, 0x0, 0x0},
		},
		{ // ::/0 (IPv6)
			IP:   net.IP{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
			Mask: net.IPMask{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
		},
	}
)

// GetBifrost retrieves the current instance of Bifrost.
// It returns a pointer to the Bifrost instance stored in the defaultBifrost atomic value.
func GetBifrost() *Bifrost {
	val, ok := defaultBifrost.Load().(*Bifrost)
	if !ok {
		return nil
	}
	return val
}

// SetBifrost sets the current instance of Bifrost.
// It stores the given Bifrost instance in the defaultBifrost atomic value.
// This function is used to set the Bifrost instance after it has been created.
// It is typically called by the top-level application code to initialize the Bifrost instance.
func SetBifrost(bifrost *Bifrost) {
	defaultBifrost.Store(bifrost)
}

// Run starts the bifrost server with the given options.
//
// mainOptions is the configuration for the bifrost server.
// err is the error that occurred during the startup process.
func Run(mainOptions config.Options) (err error) {
	// validate config file
	err = config.ValidateConfig(mainOptions, config.ModeFull)
	if err != nil {
		return err
	}

	netpollConfig := netpoll.Config{}

	if mainOptions.EventLoops > 0 {
		netpollConfig.PollerNum = mainOptions.EventLoops
	}

	if mainOptions.Gopool {
		cgopool.SetPanicHandler(func(ctx context.Context, _ any) {
			if r := recover(); r != nil {
				var e error
				switch v := r.(type) {
				case error:
					e = v
				default:
					e = fmt.Errorf("%v", v)
				}
				stackTrace := cast.B2S(debug.Stack())
				slog.ErrorContext(ctx, "netpoll panic recovered",
					slog.String("error", e.Error()),
					slog.String("stack", stackTrace),
				)
			}
		})
		netpollConfig.Runner = cgopool.CtxGo
		safety.Go = cgopool.CtxGo
	} else {
		netpollConfig.Runner = func(ctx context.Context, f func()) {
			go safety.Go(ctx, f)
		}
	}

	err = netpoll.Configure(netpollConfig)
	if err != nil {
		return err
	}

	err = redis.Initialize(context.Background(), mainOptions.Redis)
	if err != nil {
		return err
	}

	bifrost, err := NewBifrost(mainOptions, ModeNormal)
	if err != nil {
		slog.Error("failed to start bifrost", "error", err)
		return err
	}
	SetBifrost(bifrost)

	ctx := context.Background()

	config.OnChanged = func() error {
		slog.Debug("reloading...")

		if mainOptions.ConfigPath() != "" {
			newMainOptions, e := config.Load(mainOptions.ConfigPath())
			if e != nil {
				slog.Error("failed to load config", "error", e)
				return e
			}
			mainOptions = newMainOptions
		}

		oldBifrost := GetBifrost()
		if oldBifrost != nil && sameOptions(mainOptions, *oldBifrost.options) {
			slog.Info("bifrost config is unchanged, reload skipped")
			return nil
		}

		// validate config file
		err = config.ValidateConfig(mainOptions, config.ModeFull)
		if err != nil {
			return err
		}

		newBifrost, e := NewBifrost(mainOptions, ModeReload)
		if e != nil {
			return e
		}

		isReloaded := false

		for id, httpServer := range bifrost.httpServers {
			newHTTPServer, found := newBifrost.httpServers[id]
			if found && httpServer.Bind() == newHTTPServer.Bind() {
				httpServer.SetEngine(newHTTPServer.Engine())
				_ = newHTTPServer.Shutdown(ctx)
				isReloaded = true
			}
		}

		if oldBifrost != nil {
			applyReloadSwap(oldBifrost, newBifrost)
		}

		slog.Log(ctx, log.LevelNotice, "bifrost is reloaded successfully", "isReloaded", isReloaded)

		return nil
	}

	if mainOptions.IsWatch() {
		err = config.Watch()
		if err != nil {
			return err
		}
	}

	go safety.Go(context.Background(), func() {
		bifrost.Run()
	})

	go safety.Go(context.Background(), func() {
		// Readiness check: verify all HTTP servers are accepting connections
		const (
			defaultReadinessTimeout = 30 * time.Second
			defaultProbeTimeout     = 2 * time.Second
			readinessRetryInterval  = 500 * time.Millisecond
		)
		readinessTimeout := defaultReadinessTimeout
		readinessStart := time.Now()
		readinessDeadline := readinessStart.Add(readinessTimeout)

		slog.Debug(
			"starting readiness check for HTTP servers",
			"timeout",
			readinessTimeout,
			"serverCount",
			len(bifrost.httpServers),
		)

		for serverID, httpServer := range bifrost.httpServers {
			serverReady := false
			attempts := 0

			for time.Now().Before(readinessDeadline) {
				attempts++
				dialer := &net.Dialer{
					Timeout: defaultProbeTimeout,
				}
				conn, err := dialer.DialContext(ctx, "tcp", httpServer.Bind())
				if err == nil {
					_ = conn.Close()
					serverReady = true
					slog.Debug("HTTP server is ready",
						"serverID", serverID,
						"bind", httpServer.Bind(),
						"attempts", attempts,
						"elapsed", time.Since(readinessStart).Round(time.Millisecond),
					)
					break
				}
				time.Sleep(readinessRetryInterval)
			}

			if !serverReady {
				slog.Error("HTTP server failed readiness check",
					"serverID", serverID,
					"bind", httpServer.Bind(),
					"attempts", attempts,
					"timeout", readinessTimeout,
				)
				return
			}
		}

		readinessElapsed := time.Since(readinessStart).Round(time.Millisecond)
		slog.Log(ctx, log.LevelNotice, "bifrost is started successfully",
			"pid", os.Getpid(),
			"routes", len(bifrost.options.Routes),
			"services", len(bifrost.options.Services),
			"middlewares", len(bifrost.options.Middlewares),
			"upstreams", len(bifrost.options.Upstreams),
			"readinessCheckDuration", readinessElapsed,
		)

		// In Master-Worker mode, the Master handles hot reload via SIGHUP
		// Worker just needs to run until it receives SIGTERM
	})

	var sigs os.Signal

	defer func() {
		// shutdown bifrost
		if sigs == syscall.SIGINT {
			_ = shutdown(ctx, ShutdownImmediate)
			return
		}
		_ = shutdown(ctx, ShutdownGraceful)
	}()

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	sigs = <-stopChan

	slog.Debug("received shutdown signal", "signal", sigs, "pid", os.Getpid())
	return nil
}

// sameOptions reports whether two loaded configurations are identical. RoutesMap is left out: it is the parse tree of
// the main file's routes, with their line numbers and comments, and Routes holds what it says.
func sameOptions(a, b config.Options) bool {
	a.RoutesMap, b.RoutesMap = nil, nil
	return reflect.DeepEqual(a, b)
}

func shutdown(ctx context.Context, mode ShutdownMode) error {
	bifrost := GetBifrost()
	if bifrost != nil {
		var err error

		if mode == ShutdownImmediate {
			err = bifrost.ShutdownNow(ctx)
		} else {
			err = bifrost.Shutdown(ctx)
		}

		if err != nil {
			slog.ErrorContext(ctx, "failed to shutdown server", "error", err)
			return err
		}
	}

	slog.Log(ctx, log.LevelNotice, "bifrost is shutdown successfully", "pid", os.Getpid())
	return nil
}

func applyReloadSwap(oldBifrost, newBifrost *Bifrost) {
	_ = oldBifrost.Close()

	// Update oldBifrost with new resources to prevent leak in next reload
	// and to ensure GetBifrost() returns correct data.
	// Tracer and metrics providers are not updated here as they are not re-created on reload.
	oldBifrost.services = newBifrost.services
	oldBifrost.resolver = newBifrost.resolver
	oldBifrost.middlewares = newBifrost.middlewares
	oldBifrost.upstreamManager = newBifrost.upstreamManager
	oldBifrost.options = newBifrost.options
}

func fullURI(req *protocol.Request) string {
	buf := bytebufferpool.Get()
	defer bytebufferpool.Put(buf)

	_, _ = buf.Write(req.Method())
	_, _ = buf.Write(spaceByte)
	_, _ = buf.Write(req.URI().FullURI())
	return buf.String()
}

// waitTimeout waits for the waiter for the specified max timeout.
// Returns true if waiting timed out.
func waitTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	c := make(chan struct{})
	go safety.Go(context.Background(), func() {
		defer close(c)
		wg.Wait()
	})
	select {
	case <-c:
		return false // completed normally
	case <-time.After(timeout):
		return true // timed out
	}
}
