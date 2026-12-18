package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/nite-coder/bifrost/pkg/balancer"
	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/log"
	"github.com/nite-coder/bifrost/pkg/resolver"
	"github.com/nite-coder/bifrost/pkg/target"
)

const (
	testHealthPath         = "/readyz"
	testCheckInterval      = 20 * time.Millisecond
	testCheckTimeout       = 10 * time.Millisecond
	testEventuallyWait     = 2 * time.Second
	testEventuallyTick     = 10 * time.Millisecond
	testDefaultThreshold   = 2
	testSelectSampleCount  = 100
	testPassiveSampleCount = 50
)

func newHealthTestBifrost(t *testing.T, maxFails uint, failTimeout time.Duration) *Bifrost {
	t.Helper()

	dnsResolver, err := resolver.NewResolver(resolver.Options{SkipTest: true})
	require.NoError(t, err)
	t.Cleanup(dnsResolver.Close)

	return &Bifrost{
		options: &config.Options{
			SkipResolver: true,
			Default: config.DefaultOptions{
				Upstream: config.DefaultUpstreamOptions{
					MaxFails:    maxFails,
					FailTimeout: failTimeout,
				},
			},
		},
		resolver: dnsResolver,
	}
}

type healthProbeServer struct {
	server        *httptest.Server
	addr          string
	status        atomic.Int32
	probes        atomic.Int64
	totalRequests atomic.Int64
}

func newHealthProbeServer(t *testing.T, initialStatus int32) *healthProbeServer {
	t.Helper()

	h := &healthProbeServer{}
	h.status.Store(initialStatus)

	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.totalRequests.Add(1)
		if r.URL.Path == testHealthPath {
			h.probes.Add(1)
			w.WriteHeader(int(h.status.Load()))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(h.server.Close)

	h.addr = h.server.Listener.Addr().String()
	return h
}

type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type slogCaptureHandler struct {
	mu      sync.Mutex
	records []capturedRecord
}

func (h *slogCaptureHandler) Enabled(_ context.Context, _ slog.Level) bool {
	return true
}

func (h *slogCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})

	h.mu.Lock()
	h.records = append(h.records, capturedRecord{
		level: r.Level,
		msg:   r.Message,
		attrs: attrs,
	})
	h.mu.Unlock()
	return nil
}

func (h *slogCaptureHandler) WithAttrs(_ []slog.Attr) slog.Handler {
	return h
}

func (h *slogCaptureHandler) WithGroup(_ string) slog.Handler {
	return h
}

func (h *slogCaptureHandler) snapshot() []capturedRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]capturedRecord, len(h.records))
	copy(out, h.records)
	return out
}

func (h *slogCaptureHandler) countByMsg(level slog.Level, msg string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for _, rec := range h.records {
		if rec.level == level && rec.msg == msg {
			count++
		}
	}
	return count
}

func (h *slogCaptureHandler) findFirst(level slog.Level, msg string) (capturedRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rec := range h.records {
		if rec.level == level && rec.msg == msg {
			return rec, true
		}
	}
	return capturedRecord{}, false
}

func captureDefaultSlog(t *testing.T) *slogCaptureHandler {
	t.Helper()
	orig := slog.Default()
	handler := &slogCaptureHandler{}
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() {
		slog.SetDefault(orig)
	})
	return handler
}

func selectAddrs(t *testing.T, u *Upstream, count int, keyFn func(i int) string) map[string]int {
	t.Helper()
	bal := u.Balancer()
	require.NotNil(t, bal)

	counts := make(map[string]int)
	for i := range count {
		var hzCtx *app.RequestContext
		if keyFn != nil {
			hzCtx = app.NewContext(0)
			hzCtx.Set("uid", keyFn(i))
		}
		ep, err := bal.Select(context.Background(), hzCtx)
		require.NoError(t, err)
		require.NotNil(t, ep)
		counts[ep.Address]++
	}
	return counts
}

func TestUpstreamHealth_FailureAndRecoveryThreshold(t *testing.T) {
	const (
		thresholdInterval = 60 * time.Millisecond
		thresholdTimeout  = 50 * time.Millisecond
	)

	var (
		failMode          atomic.Bool
		recoverMode       atomic.Bool
		failCalls         atomic.Int32
		recoverCalls      atomic.Int32
		round1Committed   = make(chan struct{}, 1)
		allowFailProbe2   = make(chan struct{})
		recover1Committed = make(chan struct{}, 1)
		allowRecProbe2    = make(chan struct{})
	)
	var closeFailOnce, closeRecOnce sync.Once
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != testHealthPath {
			w.WriteHeader(http.StatusOK)
			return
		}
		if recoverMode.Load() {
			n := recoverCalls.Add(1)
			if n == testDefaultThreshold {
				select {
				case recover1Committed <- struct{}{}:
				default:
				}
				select {
				case <-allowRecProbe2:
				case <-r.Context().Done():
				}
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		if failMode.Load() {
			n := failCalls.Add(1)
			if n == testDefaultThreshold {
				select {
				case round1Committed <- struct{}{}:
				default:
				}
				select {
				case <-allowFailProbe2:
				case <-r.Context().Done():
				}
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srvA.Close)
	t.Cleanup(func() {
		closeFailOnce.Do(func() { close(allowFailProbe2) })
		closeRecOnce.Do(func() { close(allowRecProbe2) })
	})
	addrA := srvA.Listener.Addr().String()

	srvB := newHealthProbeServer(t, http.StatusOK)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "threshold-test",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         thresholdInterval,
				Timeout:          thresholdTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(testDefaultThreshold),
			},
		},
		Targets: []config.TargetOptions{
			{Target: addrA, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// Initially both A and B are healthy and selectable.
	initialCounts := selectAddrs(t, u, testDefaultThreshold*2, nil)
	assert.Positive(t, initialCounts[addrA])
	assert.Positive(t, initialCounts[srvB.addr])

	// Trigger failures on A; when probe 2 reaches the handler, probe 1 is committed.
	failMode.Store(true)
	select {
	case <-round1Committed:
	case <-time.After(testEventuallyWait):
		t.Fatal("timed out waiting for first failure to commit")
	}

	afterFirstFail := selectAddrs(t, u, testDefaultThreshold*2, nil)
	closeFailOnce.Do(func() { close(allowFailProbe2) })
	assert.Positive(t, afterFirstFail[addrA], "first failure below threshold must keep endpoint selectable")

	// After the second consecutive 503, 100 consecutive selections must all pick B.
	require.Eventually(t, func() bool {
		counts := selectAddrs(t, u, testSelectSampleCount, nil)
		return counts[addrA] == 0 && counts[srvB.addr] == testSelectSampleCount
	}, testEventuallyWait, testEventuallyTick)

	// Switch A back to 200; when recovery probe 2 reaches the handler, probe 1 is committed.
	recoverMode.Store(true)
	select {
	case <-recover1Committed:
	case <-time.After(testEventuallyWait):
		t.Fatal("timed out waiting for first recovery to commit")
	}

	afterFirstRecover := selectAddrs(t, u, testDefaultThreshold*2, nil)
	closeRecOnce.Do(func() { close(allowRecProbe2) })
	assert.Zero(t, afterFirstRecover[addrA], "first success below threshold must keep endpoint excluded")

	// After the second consecutive 200, A becomes selectable again.
	require.Eventually(t, func() bool {
		counts := selectAddrs(t, u, testDefaultThreshold*2, nil)
		return counts[addrA] > 0 && counts[srvB.addr] > 0
	}, testEventuallyWait, testEventuallyTick)
}

func TestUpstreamHealth_TimeoutIsolation(t *testing.T) {
	logs := captureDefaultSlog(t)

	releaseA := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseA) })
	})

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-releaseA:
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseA) })
		srvA.Close()
	})
	addrA := srvA.Listener.Addr().String()

	srvB := newHealthProbeServer(t, http.StatusOK)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "timeout-isolation",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         testCheckInterval,
				Timeout:          testCheckTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(1),
			},
		},
		Targets: []config.TargetOptions{
			{Target: addrA, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// First synchronous round already probed B without being blocked by A.
	assert.GreaterOrEqual(t, srvB.probes.Load(), int64(1))

	// A was timed out in the initial round and remains excluded across subsequent rounds.
	require.Eventually(t, func() bool {
		counts := selectAddrs(t, u, testSelectSampleCount, nil)
		return counts[addrA] == 0 && counts[srvB.addr] == testSelectSampleCount && srvB.probes.Load() >= 3
	}, testEventuallyWait, testEventuallyTick)

	warnRec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
	require.True(t, ok)
	assert.Equal(t, "timeout", warnRec.attrs["reason"])
}

func TestUpstreamHealth_InitialSyncRound(t *testing.T) {
	srvA := newHealthProbeServer(t, http.StatusOK)
	addrA := srvA.addr
	srvA.server.Close() // Closed before creating upstream so initial round sees connection failure.

	srvB := newHealthProbeServer(t, http.StatusOK)

	const (
		longInterval = 500 * time.Millisecond
		probeTimeout = 50 * time.Millisecond
	)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	start := time.Now()
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "initial-sync",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         longInterval,
				Timeout:          probeTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(testDefaultThreshold),
			},
		},
		Targets: []config.TargetOptions{
			{Target: addrA, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	elapsed := time.Since(start)
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	assert.Less(t, elapsed, probeTimeout+250*time.Millisecond)

	// Immediately upon return (before any second ticker round), the very first selections must pick B.
	counts := selectAddrs(t, u, testSelectSampleCount, nil)
	assert.Zero(t, counts[addrA], "closed endpoint must be unhealthy immediately after newUpstream")
	assert.Equal(t, testSelectSampleCount, counts[srvB.addr])
}

func TestUpstreamHealth_FailOpenAndRecovery(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := newHealthProbeServer(t, http.StatusServiceUnavailable)
	srvB := newHealthProbeServer(t, http.StatusServiceUnavailable)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "fail-open-test",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         testCheckInterval,
				Timeout:          testCheckTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(testDefaultThreshold),
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.addr, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// All endpoints unhealthy -> fail open: both selectable, Warn logged once.
	const minProbesWhileOpen = 4
	require.Eventually(t, func() bool {
		return srvA.probes.Load() >= minProbesWhileOpen &&
			logs.countByMsg(slog.LevelWarn, "all endpoints failed active health check, sending to all") == 1
	}, testEventuallyWait, testEventuallyTick)

	counts := selectAddrs(t, u, testDefaultThreshold*2, nil)
	assert.Positive(t, counts[srvA.addr])
	assert.Positive(t, counts[srvB.addr])
	assert.Equal(t, 1, logs.countByMsg(slog.LevelWarn, "all endpoints failed active health check, sending to all"))

	// Recover B -> Notice logged once for exiting fail-open, and only B is selected.
	srvB.status.Store(http.StatusOK)
	require.Eventually(t, func() bool {
		c := selectAddrs(t, u, testDefaultThreshold*2, nil)
		return c[srvA.addr] == 0 && c[srvB.addr] == testDefaultThreshold*2 &&
			logs.countByMsg(log.LevelNotice, "upstream endpoint recovered, exiting fail-open mode") == 1
	}, testEventuallyWait, testEventuallyTick)

	probesAtRecovery := srvB.probes.Load()
	require.Eventually(t, func() bool {
		return srvB.probes.Load() >= probesAtRecovery+2
	}, testEventuallyWait, testEventuallyTick)
	assert.Equal(t, 1, logs.countByMsg(log.LevelNotice, "upstream endpoint recovered, exiting fail-open mode"))
}

func TestUpstreamHealth_PassiveDisabledIgnoresBusiness503(t *testing.T) {
	var bizHitsA atomic.Int64
	var bizHitsB atomic.Int64

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testHealthPath {
			w.WriteHeader(http.StatusOK)
			return
		}
		bizHitsA.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srvA.Close)

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testHealthPath {
			w.WriteHeader(http.StatusOK)
			return
		}
		bizHitsB.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srvB.Close)

	opts := config.NewOptions()
	opts.SkipResolver = true
	opts.Default.Upstream.MaxFails = 0
	opts.Upstreams["biz_api"] = config.UpstreamOptions{
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Passive: config.PassiveHealthOptions{MaxFails: new(uint(0))},
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         testCheckInterval,
				Timeout:          testCheckTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(testDefaultThreshold),
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.Listener.Addr().String(), Weight: 1},
			{Target: srvB.Listener.Addr().String(), Weight: 1},
		},
	}
	opts.Services["biz_svc"] = config.ServiceOptions{
		URL: "http://biz_api",
	}

	b, err := NewBifrost(opts, ModeNormal)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })

	svc, ok := b.Service("biz_svc")
	require.True(t, ok)

	for range testPassiveSampleCount {
		hzCtx := app.NewContext(0)
		hzCtx.Request.SetRequestURI("http://biz_api/biz")
		svc.ServeHTTP(context.Background(), hzCtx)
	}

	assert.Equal(t, int64(testPassiveSampleCount/2), bizHitsA.Load())
	assert.Equal(t, int64(testPassiveSampleCount/2), bizHitsB.Load())
}

func TestUpstreamHealth_CloseAndReloadNoLeak(t *testing.T) {
	t.Run("Close stops active health check goroutine", func(t *testing.T) {
		t.Cleanup(func() {
			goleak.VerifyNone(t, goleak.IgnoreCurrent())
		})

		srvA := newHealthProbeServer(t, http.StatusOK)
		bifrost := newHealthTestBifrost(t, 0, time.Second)
		u, err := newUpstream(bifrost, config.UpstreamOptions{
			ID:       "close-leak-test",
			Balancer: config.BalancerOptions{Type: "round_robin"},
			HealthCheck: config.HealthCheckOptions{
				Active: config.ActiveHealthOptions{
					Path:             testHealthPath,
					Interval:         testCheckInterval,
					Timeout:          testCheckTimeout,
					FailureThreshold: new(1),
					SuccessThreshold: new(1),
				},
			},
			Targets: []config.TargetOptions{{Target: srvA.addr, Weight: 1}},
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return srvA.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		require.NoError(t, u.Close())
	})

	t.Run("reload stops old upstream checker and starts new checker", func(t *testing.T) {
		t.Cleanup(func() {
			goleak.VerifyNone(
				t,
				goleak.IgnoreCurrent(),
				goleak.IgnoreTopFunction("github.com/nite-coder/bifrost/pkg/timecache.(*TimeCache).refresh"),
			)
		})

		oldSrv := newHealthProbeServer(t, http.StatusOK)
		newSrvHealthy := newHealthProbeServer(t, http.StatusOK)
		newSrvUnhealthy := newHealthProbeServer(t, http.StatusServiceUnavailable)

		buildOpts := func(targets []config.TargetOptions) config.Options {
			opts := config.NewOptions()
			opts.SkipResolver = true
			opts.Upstreams["api"] = config.UpstreamOptions{
				Balancer: config.BalancerOptions{Type: "round_robin"},
				HealthCheck: config.HealthCheckOptions{
					Active: config.ActiveHealthOptions{
						Path:             testHealthPath,
						Interval:         testCheckInterval,
						Timeout:          testCheckTimeout,
						FailureThreshold: new(1),
						SuccessThreshold: new(1),
					},
				},
				Targets: targets,
			}
			opts.Services["api"] = config.ServiceOptions{URL: "http://api"}
			return opts
		}

		b1, err := NewBifrost(buildOpts([]config.TargetOptions{
			{Target: oldSrv.addr, Weight: 1},
		}), ModeNormal)
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return oldSrv.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		b2, err := NewBifrost(buildOpts([]config.TargetOptions{
			{Target: newSrvUnhealthy.addr, Weight: 1},
			{Target: newSrvHealthy.addr, Weight: 1},
		}), ModeReload)
		require.NoError(t, err)
		t.Cleanup(func() { _ = b2.Close() })

		require.NoError(t, b1.Close())

		// Old backend must stop receiving probes after b1.Close().
		stoppedAt := oldSrv.probes.Load()
		assert.Never(t, func() bool {
			return oldSrv.probes.Load() > stoppedAt
		}, 100*time.Millisecond, testEventuallyTick)

		// New upstream checker runs and excludes the unhealthy target.
		newUp, found := b2.upstreamManager.Get("api")
		require.True(t, found)
		require.Eventually(t, func() bool {
			counts := selectAddrs(t, newUp, testDefaultThreshold*5, nil)
			return counts[newSrvUnhealthy.addr] == 0 && counts[newSrvHealthy.addr] == testDefaultThreshold*5 &&
				newSrvHealthy.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)
	})

	t.Run("consecutive reloads stop first and second generation checkers", func(t *testing.T) {
		t.Cleanup(func() {
			goleak.VerifyNone(
				t,
				goleak.IgnoreCurrent(),
				goleak.IgnoreTopFunction("github.com/nite-coder/bifrost/pkg/timecache.(*TimeCache).refresh"),
			)
		})

		srv1 := newHealthProbeServer(t, http.StatusOK)
		srv2 := newHealthProbeServer(t, http.StatusOK)
		srv3 := newHealthProbeServer(t, http.StatusOK)

		buildOpts := func(addr string) config.Options {
			opts := config.NewOptions()
			opts.SkipResolver = true
			opts.Upstreams["api"] = config.UpstreamOptions{
				Balancer: config.BalancerOptions{Type: "round_robin"},
				HealthCheck: config.HealthCheckOptions{
					Active: config.ActiveHealthOptions{
						Path:             testHealthPath,
						Interval:         testCheckInterval,
						Timeout:          testCheckTimeout,
						FailureThreshold: new(1),
						SuccessThreshold: new(1),
					},
				},
				Targets: []config.TargetOptions{{Target: addr, Weight: 1}},
			}
			opts.Services["api"] = config.ServiceOptions{URL: "http://api"}
			return opts
		}

		b, err := NewBifrost(buildOpts(srv1.addr), ModeNormal)
		require.NoError(t, err)
		var closeBOnce sync.Once
		closeB := func() error {
			var closeErr error
			closeBOnce.Do(func() {
				closeErr = b.Close()
			})
			return closeErr
		}
		t.Cleanup(func() { _ = closeB() })

		require.Eventually(t, func() bool {
			return srv1.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		// Reload 1 -> gen 2
		b2, err := NewBifrost(buildOpts(srv2.addr), ModeReload)
		require.NoError(t, err)
		applyReloadSwap(b, b2)

		gen1StoppedAt := srv1.probes.Load()
		assert.Never(t, func() bool {
			return srv1.probes.Load() > gen1StoppedAt
		}, 80*time.Millisecond, testEventuallyTick)
		require.Eventually(t, func() bool {
			return srv2.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		// Reload 2 -> gen 3
		b3, err := NewBifrost(buildOpts(srv3.addr), ModeReload)
		require.NoError(t, err)
		applyReloadSwap(b, b3)

		gen2StoppedAt := srv2.probes.Load()
		assert.Never(t, func() bool {
			return srv2.probes.Load() > gen2StoppedAt
		}, 80*time.Millisecond, testEventuallyTick)
		require.Eventually(t, func() bool {
			return srv3.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		require.NoError(t, closeB())

		gen3StoppedAt := srv3.probes.Load()
		assert.Never(t, func() bool {
			return srv3.probes.Load() > gen3StoppedAt
		}, 80*time.Millisecond, testEventuallyTick)
	})
}

func TestUpstreamHealth_CustomPort(t *testing.T) {
	t.Run("zero port uses target port", func(t *testing.T) {
		srvA := newHealthProbeServer(t, http.StatusServiceUnavailable)
		srvB := newHealthProbeServer(t, http.StatusOK)

		bifrost := newHealthTestBifrost(t, 0, time.Second)
		u, err := newUpstream(bifrost, config.UpstreamOptions{
			ID:       "default-port",
			Balancer: config.BalancerOptions{Type: "round_robin"},
			HealthCheck: config.HealthCheckOptions{
				Active: config.ActiveHealthOptions{
					Path:             testHealthPath,
					Interval:         testCheckInterval,
					Timeout:          testCheckTimeout,
					Port:             0,
					FailureThreshold: new(1),
					SuccessThreshold: new(1),
				},
			},
			Targets: []config.TargetOptions{
				{Target: srvA.addr, Weight: 1},
				{Target: srvB.addr, Weight: 1},
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = u.Close() })

		assert.GreaterOrEqual(t, srvA.probes.Load(), int64(1))
		assert.GreaterOrEqual(t, srvB.probes.Load(), int64(1))
		counts := selectAddrs(t, u, testDefaultThreshold*5, nil)
		assert.Zero(t, counts[srvA.addr])
	})

	t.Run("explicit port overrides target port", func(t *testing.T) {
		healthSrv := newHealthProbeServer(t, http.StatusOK)
		_, portStr, err := net.SplitHostPort(healthSrv.addr)
		require.NoError(t, err)
		healthPort, err := strconv.Atoi(portStr)
		require.NoError(t, err)

		// Target server returns 503 on /readyz, so if the target port were probed, it would fail.
		targetA := newHealthProbeServer(t, http.StatusServiceUnavailable)

		bifrost := newHealthTestBifrost(t, 0, time.Second)
		u, err := newUpstream(bifrost, config.UpstreamOptions{
			ID:       "custom-port",
			Balancer: config.BalancerOptions{Type: "round_robin"},
			HealthCheck: config.HealthCheckOptions{
				Active: config.ActiveHealthOptions{
					Path:             testHealthPath,
					Interval:         testCheckInterval,
					Timeout:          testCheckTimeout,
					Port:             healthPort,
					FailureThreshold: new(1),
					SuccessThreshold: new(1),
				},
			},
			Targets: []config.TargetOptions{
				{Target: targetA.addr, Weight: 1},
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = u.Close() })

		require.Eventually(t, func() bool {
			return healthSrv.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)
		assert.Zero(t, targetA.probes.Load(), "target's own port must not be probed when port is overridden")

		ep := u.Endpoints()[0]
		assert.True(t, ep.State.IsActiveHealthy())

		healthSrv.status.Store(http.StatusServiceUnavailable)
		require.Eventually(t, func() bool {
			return !ep.State.IsActiveHealthy()
		}, testEventuallyWait, testEventuallyTick)
	})
}

func TestUpstreamHealth_AllBalancers(t *testing.T) {
	tests := []struct {
		name         string
		balancerOpts config.BalancerOptions
		keyFn        func(i int) string
	}{
		{
			name:         "round_robin",
			balancerOpts: config.BalancerOptions{Type: "round_robin"},
		},
		{
			name:         "random",
			balancerOpts: config.BalancerOptions{Type: "random"},
		},
		{
			name:         "weighted",
			balancerOpts: config.BalancerOptions{Type: "weighted"},
		},
		{
			name: "chash",
			balancerOpts: config.BalancerOptions{
				Type:   "chash",
				Params: map[string]any{"hash_on": "$var.uid"},
			},
			keyFn: func(i int) string {
				return fmt.Sprintf("user-%d", i)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srvA := newHealthProbeServer(t, http.StatusOK)
			srvB := newHealthProbeServer(t, http.StatusOK)

			bifrost := newHealthTestBifrost(t, 0, time.Second)
			u, err := newUpstream(bifrost, config.UpstreamOptions{
				ID:       "balancer-" + tt.name,
				Balancer: tt.balancerOpts,
				HealthCheck: config.HealthCheckOptions{
					Active: config.ActiveHealthOptions{
						Path:             testHealthPath,
						Interval:         testCheckInterval,
						Timeout:          testCheckTimeout,
						FailureThreshold: new(testDefaultThreshold),
						SuccessThreshold: new(testDefaultThreshold),
					},
				},
				Targets: []config.TargetOptions{
					{Target: srvA.addr, Weight: 1},
					{Target: srvB.addr, Weight: 1},
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = u.Close() })

			// 1. A fails -> excluded across all selections.
			srvA.status.Store(http.StatusServiceUnavailable)
			require.Eventually(t, func() bool {
				counts := selectAddrs(t, u, testSelectSampleCount, tt.keyFn)
				return counts[srvA.addr] == 0 && counts[srvB.addr] == testSelectSampleCount
			}, testEventuallyWait, testEventuallyTick)

			// 2. B also fails -> fail open: both A and B become selectable again without error.
			srvB.status.Store(http.StatusServiceUnavailable)
			require.Eventually(t, func() bool {
				counts := selectAddrs(t, u, testSelectSampleCount, tt.keyFn)
				return counts[srvA.addr] > 0 && counts[srvB.addr] > 0
			}, testEventuallyWait, testEventuallyTick)
		})
	}
}

func TestUpstreamHealth_Logging(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := newHealthProbeServer(t, http.StatusOK)
	srvB := newHealthProbeServer(t, http.StatusOK)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "log-test",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         testCheckInterval,
				Timeout:          testCheckTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(testDefaultThreshold),
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.addr, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// Steady healthy probing must not emit logs.
	require.Eventually(t, func() bool {
		return srvA.probes.Load() >= 3
	}, testEventuallyWait, testEventuallyTick)
	assert.Empty(t, logs.snapshot(), "healthy probes must not emit log records")

	// Mark A unhealthy -> Warn with expected fields.
	srvA.status.Store(http.StatusServiceUnavailable)
	require.Eventually(t, func() bool {
		_, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
		return ok
	}, testEventuallyWait, testEventuallyTick)

	warnRec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
	require.True(t, ok)
	assert.Equal(t, "log-test", warnRec.attrs["upstream_id"])
	assert.Equal(t, srvA.addr, warnRec.attrs["target"])
	assert.Equal(t, "status 503", warnRec.attrs["reason"])
	assert.Equal(t, int64(testDefaultThreshold), warnRec.attrs["consecutive_failures"])

	// Recover A -> Notice with expected fields.
	srvA.status.Store(http.StatusOK)
	require.Eventually(t, func() bool {
		_, found := logs.findFirst(log.LevelNotice, "upstream endpoint marked healthy")
		return found
	}, testEventuallyWait, testEventuallyTick)

	noticeRec, ok := logs.findFirst(log.LevelNotice, "upstream endpoint marked healthy")
	require.True(t, ok)
	assert.Equal(t, "log-test", noticeRec.attrs["upstream_id"])
	assert.Equal(t, srvA.addr, noticeRec.attrs["target"])
}

func TestUpstreamHealth_DisabledUnchanged(t *testing.T) {
	srvA := newHealthProbeServer(t, http.StatusServiceUnavailable)
	srvB := newHealthProbeServer(t, http.StatusServiceUnavailable)

	bifrost := newHealthTestBifrost(t, 1, time.Minute)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "active-disabled",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:     "",
				Interval: testCheckInterval,
				Timeout:  testCheckTimeout,
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.addr, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	assert.Never(t, func() bool {
		return srvA.totalRequests.Load() > 0 || srvB.totalRequests.Load() > 0
	}, 60*time.Millisecond, testEventuallyTick)

	eps := u.Endpoints()
	require.Len(t, eps, 2)
	eps[0].State.RecordFailure()
	eps[1].State.RecordFailure()

	_, err = u.Balancer().Select(context.Background(), nil)
	require.ErrorIs(t, err, balancer.ErrNotAvailable)
}

func TestUpstreamHealth_HelpersCheckEndpointState(t *testing.T) {
	// Ensure target.Endpoint state fields are initialized healthy when active check is disabled.
	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "state-init",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		Targets: []config.TargetOptions{
			{Target: "127.0.0.1:65432", Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	eps := u.Endpoints()
	require.Len(t, eps, 1)
	assert.True(t, eps[0].State.IsActiveHealthy())
	assert.True(t, eps[0].State.IsAvailable())
}

// Verify endpoint type remains compatible with target.Endpoint.
var _ *target.Endpoint
