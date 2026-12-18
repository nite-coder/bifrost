package gateway

import (
	"context"
	"errors"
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
	"github.com/nite-coder/bifrost/pkg/provider"
	"github.com/nite-coder/bifrost/pkg/resolver"
)

const (
	testHealthPath         = "/readyz"
	testCheckInterval      = 250 * time.Millisecond
	testCheckTimeout       = 200 * time.Millisecond
	testEventuallyWait     = 5 * time.Second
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
	mu       sync.Mutex
	records  []capturedRecord
	onHandle func(slog.Record)
}

func (h *slogCaptureHandler) Enabled(_ context.Context, _ slog.Level) bool {
	return true
}

func (h *slogCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	cb := h.onHandle
	h.mu.Unlock()
	if cb != nil {
		cb(r)
	}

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
		thresholdInterval = 250 * time.Millisecond
		thresholdTimeout  = 200 * time.Millisecond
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
		recover2Committed = make(chan struct{}, 1)
		allowRecProbe3    = make(chan struct{})
	)
	var closeFailOnce, closeRec2Once, closeRec3Once sync.Once
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != testHealthPath {
			w.WriteHeader(http.StatusOK)
			return
		}
		if recoverMode.Load() {
			n := recoverCalls.Add(1)
			switch n {
			case testDefaultThreshold:
				select {
				case recover1Committed <- struct{}{}:
				default:
				}
				select {
				case <-allowRecProbe2:
				case <-r.Context().Done():
				}
			case testDefaultThreshold + 1:
				select {
				case recover2Committed <- struct{}{}:
				default:
				}
				select {
				case <-allowRecProbe3:
				case <-r.Context().Done():
				}
			default:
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
		closeRec2Once.Do(func() { close(allowRecProbe2) })
		closeRec3Once.Do(func() { close(allowRecProbe3) })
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
	closeRec2Once.Do(func() { close(allowRecProbe2) })
	assert.Zero(t, afterFirstRecover[addrA], "first success below threshold must keep endpoint excluded")

	// When recovery probe 3 reaches the handler, recovery probe 2 (== threshold 2) is committed.
	select {
	case <-recover2Committed:
	case <-time.After(testEventuallyWait):
		t.Fatal("timed out waiting for second recovery to commit")
	}

	afterSecondRecover := selectAddrs(t, u, testDefaultThreshold*2, nil)
	closeRec3Once.Do(func() { close(allowRecProbe3) })
	assert.Positive(t, afterSecondRecover[addrA], "exactly success_threshold successes must restore endpoint")
}

func TestUpstreamHealth_TimeoutIsolation(t *testing.T) {
	const (
		isolationInterval = 300 * time.Millisecond
		isolationTimeout  = 200 * time.Millisecond
	)

	logs := captureDefaultSlog(t)

	releaseA := make(chan struct{})
	aEntered := make(chan struct{})
	bEntered := make(chan struct{})
	var (
		releaseOnce sync.Once
		aOnce       sync.Once
		bOnce       sync.Once
		aCalls      atomic.Int32
		bCalls      atomic.Int32
		aSawB       atomic.Bool
		bSawA       atomic.Bool
	)

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if aCalls.Add(1) == 1 {
			aOnce.Do(func() { close(aEntered) })
			select {
			case <-bEntered:
				aSawB.Store(true)
			case <-r.Context().Done():
			}
		}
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

	var bProbes atomic.Int64
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testHealthPath {
			bProbes.Add(1)
			if bCalls.Add(1) == 1 {
				bOnce.Do(func() { close(bEntered) })
				select {
				case <-aEntered:
					bSawA.Store(true)
				case <-r.Context().Done():
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srvB.Close)
	addrB := srvB.Listener.Addr().String()

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "timeout-isolation",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         isolationInterval,
				Timeout:          isolationTimeout,
				FailureThreshold: new(testDefaultThreshold),
				SuccessThreshold: new(1),
			},
		},
		Targets: []config.TargetOptions{
			{Target: addrA, Weight: 1},
			{Target: addrB, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// First synchronous round ran A and B concurrently before A timed out.
	assert.True(t, aSawB.Load(), "B must be probed concurrently before A times out")
	assert.True(t, bSawA.Load(), "A must enter probe concurrently before B times out")
	assert.GreaterOrEqual(t, bProbes.Load(), int64(1))

	// A was timed out in the initial round and remains excluded across subsequent rounds.
	require.Eventually(t, func() bool {
		counts := selectAddrs(t, u, testSelectSampleCount, nil)
		return counts[addrA] == 0 && counts[addrB] == testSelectSampleCount && bProbes.Load() >= 3
	}, testEventuallyWait, testEventuallyTick)

	warnRec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
	require.True(t, ok)
	assert.Equal(t, "timeout", warnRec.attrs["reason"])
}

func TestUpstreamHealth_InitialSyncRound(t *testing.T) {
	logs := captureDefaultSlog(t)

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

	warnRec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
	require.True(t, ok)
	reason, ok := warnRec.attrs["reason"].(string)
	require.True(t, ok)
	assert.NotEqual(t, "timeout", reason)
	assert.Contains(t, reason, "connection refused")
}

func TestUpstreamHealth_FailOpenAndRecovery(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := newHealthProbeServer(t, http.StatusOK)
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
				FailureThreshold: new(1),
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

	// At the exact moment the last healthy endpoint logs unhealthy, fail-open must already be active.
	eps := u.Endpoints()
	require.Len(t, eps, 2)
	var failOpenAtLog atomic.Bool
	var availableAtLog atomic.Bool
	logs.mu.Lock()
	logs.onHandle = func(r slog.Record) {
		if r.Message == "upstream endpoint marked unhealthy" {
			failOpenAtLog.Store(u.health.failOpen.Load())
			allAvail := eps[0].State.IsAvailable() && eps[1].State.IsAvailable()
			availableAtLog.Store(allAvail)
		}
	}
	logs.mu.Unlock()

	srvA.status.Store(http.StatusServiceUnavailable)

	// All endpoints unhealthy -> fail open: both selectable, Warn logged once.
	const minProbesWhileOpen = 4
	require.Eventually(t, func() bool {
		return srvA.probes.Load() >= minProbesWhileOpen &&
			logs.countByMsg(slog.LevelWarn, "all endpoints failed active health check, sending to all") == 1
	}, testEventuallyWait, testEventuallyTick)

	assert.True(t, failOpenAtLog.Load(), "fail-open flag must be set before marking last endpoint unhealthy")
	assert.True(t, availableAtLog.Load(), "no window may exist where all endpoints are unavailable")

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
		ignore := goleak.IgnoreCurrent()
		t.Cleanup(func() {
			goleak.VerifyNone(t, ignore)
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

		closed := make(chan error, 1)
		go func() {
			closed <- u.Close()
		}()
		select {
		case closeErr := <-closed:
			require.NoError(t, closeErr)
		case <-time.After(time.Second):
			t.Fatal("Upstream.Close did not return promptly")
		}
	})

	t.Run("reload stops old upstream checker and starts new checker", func(t *testing.T) {
		ignore := goleak.IgnoreCurrent()
		t.Cleanup(func() {
			goleak.VerifyNone(
				t,
				ignore,
				goleak.IgnoreTopFunction("github.com/nite-coder/bifrost/pkg/timecache.(*TimeCache).refresh"),
				goleak.IgnoreTopFunction("github.com/cloudwego/gopkg/concurrency/gopool.(*GoPool).runWorker"),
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

		// Old backend must stop receiving periodic probes after b1.Close() (at most 1 already-sent canceled request may finish draining).
		stoppedAt := oldSrv.probes.Load()
		assert.Never(t, func() bool {
			return oldSrv.probes.Load() > stoppedAt+1
		}, 3*testCheckInterval, testEventuallyTick)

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
		ignore := goleak.IgnoreCurrent()
		t.Cleanup(func() {
			goleak.VerifyNone(
				t,
				ignore,
				goleak.IgnoreTopFunction("github.com/nite-coder/bifrost/pkg/timecache.(*TimeCache).refresh"),
				goleak.IgnoreTopFunction("github.com/cloudwego/gopkg/concurrency/gopool.(*GoPool).runWorker"),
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
			return srv1.probes.Load() > gen1StoppedAt+1
		}, 3*testCheckInterval, testEventuallyTick)
		require.Eventually(t, func() bool {
			return srv2.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		// Reload 2 -> gen 3
		b3, err := NewBifrost(buildOpts(srv3.addr), ModeReload)
		require.NoError(t, err)
		applyReloadSwap(b, b3)

		gen2StoppedAt := srv2.probes.Load()
		assert.Never(t, func() bool {
			return srv2.probes.Load() > gen2StoppedAt+1
		}, 3*testCheckInterval, testEventuallyTick)
		require.Eventually(t, func() bool {
			return srv3.probes.Load() >= 2
		}, testEventuallyWait, testEventuallyTick)

		require.NoError(t, closeB())

		gen3StoppedAt := srv3.probes.Load()
		assert.Never(t, func() bool {
			return srv3.probes.Load() > gen3StoppedAt+1
		}, 3*testCheckInterval, testEventuallyTick)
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
		logs := captureDefaultSlog(t)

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
		assert.Empty(t, logs.snapshot(), "target must stay healthy while override health port returns 200")

		healthSrv.status.Store(http.StatusServiceUnavailable)
		require.Eventually(t, func() bool {
			rec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
			return ok && rec.attrs["target"] == targetA.addr && rec.attrs["reason"] == "status 503"
		}, testEventuallyWait, testEventuallyTick)
		assert.Zero(t, targetA.probes.Load())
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

func TestUpstreamHealth_DisabledInitialEndpointAvailable(t *testing.T) {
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
	assert.True(t, eps[0].State.IsAvailable())

	selected, err := u.Balancer().Select(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:65432", selected.Address)
}

func TestUpstreamHealth_DefaultThresholds(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := newHealthProbeServer(t, http.StatusOK)
	srvB := newHealthProbeServer(t, http.StatusOK)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "default-thresholds",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:     testHealthPath,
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

	// Default failure_threshold=1 removes A on the first 503.
	srvA.status.Store(http.StatusServiceUnavailable)
	require.Eventually(t, func() bool {
		counts := selectAddrs(t, u, testSelectSampleCount, nil)
		return counts[srvA.addr] == 0 && counts[srvB.addr] == testSelectSampleCount
	}, testEventuallyWait, testEventuallyTick)

	warnRec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
	require.True(t, ok)
	assert.Equal(t, int64(1), warnRec.attrs["consecutive_failures"])

	// Default success_threshold=1 restores A on the first 200.
	srvA.status.Store(http.StatusOK)
	require.Eventually(t, func() bool {
		counts := selectAddrs(t, u, testDefaultThreshold*2, nil)
		return counts[srvA.addr] > 0 && counts[srvB.addr] > 0
	}, testEventuallyWait, testEventuallyTick)
}

func TestUpstreamHealth_RedirectCountsAsFailure(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testHealthPath {
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srvA.Close)
	addrA := srvA.Listener.Addr().String()

	srvB := newHealthProbeServer(t, http.StatusOK)

	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "redirect-fail",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:     testHealthPath,
				Interval: testCheckInterval,
				Timeout:  testCheckTimeout,
			},
		},
		Targets: []config.TargetOptions{
			{Target: addrA, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	counts := selectAddrs(t, u, testSelectSampleCount, nil)
	assert.Zero(t, counts[addrA], "302 redirect probe must mark endpoint unhealthy")
	assert.Equal(t, testSelectSampleCount, counts[srvB.addr])

	warnRec, ok := logs.findFirst(slog.LevelWarn, "upstream endpoint marked unhealthy")
	require.True(t, ok)
	assert.Equal(t, "status 302", warnRec.attrs["reason"])
}

func TestActiveChecker_CanceledRunRoundCommitsNothing(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := newHealthProbeServer(t, http.StatusOK)
	srvB := newHealthProbeServer(t, http.StatusOK)

	const longInterval = 5 * time.Second
	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "canceled-round",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:     testHealthPath,
				Interval: longInterval,
				Timeout:  200 * time.Millisecond,
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.addr, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	srvA.status.Store(http.StatusServiceUnavailable)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	u.health.runRound(canceledCtx, roundPeriodic)

	counts := selectAddrs(t, u, testDefaultThreshold*2, nil)
	assert.Positive(t, counts[srvA.addr], "canceled round must not commit failure state")
	assert.Empty(t, logs.snapshot(), "canceled round must not emit logs")
}

func TestUpstreamHealth_FailOpenRecomputedOnEndpointChange(t *testing.T) {
	logs := captureDefaultSlog(t)

	srvA := newHealthProbeServer(t, http.StatusOK)
	srvB := newHealthProbeServer(t, http.StatusServiceUnavailable)
	srvC := newHealthProbeServer(t, http.StatusOK)

	const longInterval = 5 * time.Second
	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "recompute-fail-open",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:     testHealthPath,
				Interval: longInterval,
				Timeout:  200 * time.Millisecond,
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.addr, Weight: 1},
			{Target: srvB.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// Discovery removes the only healthy endpoint (A), leaving only unhealthy B.
	addrB, err := net.ResolveTCPAddr("tcp", srvB.addr)
	require.NoError(t, err)
	err = u.refreshEndpoints([]provider.DiscoveryResult{
		{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
	})
	require.NoError(t, err)

	eps := u.Endpoints()
	require.Len(t, eps, 1)
	assert.True(t, eps[0].State.IsAvailable(), "fail open must be recomputed immediately on endpoint removal")
	selected, err := u.Balancer().Select(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, srvB.addr, selected.Address)
	assert.Equal(t, 1, logs.countByMsg(slog.LevelWarn, "all endpoints failed active health check, sending to all"))

	// Discovery adds healthy C while in fail-open -> exits fail-open immediately (Notice logged once).
	addrC, err := net.ResolveTCPAddr("tcp", srvC.addr)
	require.NoError(t, err)
	err = u.refreshEndpoints([]provider.DiscoveryResult{
		{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
		{Target: srvC.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrC, 1)}},
	})
	require.NoError(t, err)

	counts := selectAddrs(t, u, testSelectSampleCount, nil)
	assert.Zero(t, counts[srvB.addr], "unhealthy B must be excluded once healthy C is added")
	assert.Equal(t, testSelectSampleCount, counts[srvC.addr])
	assert.Equal(t, 1, logs.countByMsg(log.LevelNotice, "upstream endpoint recovered, exiting fail-open mode"))
}

func TestUpstreamHealth_RemovedAndReaddedEndpointResetsCounts(t *testing.T) {
	srvA := newHealthProbeServer(t, http.StatusOK)
	srvB := newHealthProbeServer(t, http.StatusOK)

	const longInterval = 5 * time.Second
	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "reset-counts",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         longInterval,
				Timeout:          200 * time.Millisecond,
				FailureThreshold: new(testDefaultThreshold),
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

	// 1st failure on A (< threshold 2) -> still selectable.
	srvA.status.Store(http.StatusServiceUnavailable)
	u.health.runRound(context.Background(), roundPeriodic)
	counts := selectAddrs(t, u, testDefaultThreshold*2, nil)
	assert.Positive(t, counts[srvA.addr])

	// Remove A, then re-add A before the next round runs.
	addrA, err := net.ResolveTCPAddr("tcp", srvA.addr)
	require.NoError(t, err)
	addrB, err := net.ResolveTCPAddr("tcp", srvB.addr)
	require.NoError(t, err)

	err = u.refreshEndpoints([]provider.DiscoveryResult{
		{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
	})
	require.NoError(t, err)

	err = u.refreshEndpoints([]provider.DiscoveryResult{
		{Target: srvA.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrA, 1)}},
		{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
	})
	require.NoError(t, err)

	// First failure after re-add must start from zero counts and keep A selectable.
	u.health.runRound(context.Background(), roundPeriodic)
	afterFirstAfterReadd := selectAddrs(t, u, testDefaultThreshold*2, nil)
	assert.Positive(t, afterFirstAfterReadd[srvA.addr], "re-added endpoint must start with zero failure count")

	// Second failure after re-add reaches threshold 2 and removes A.
	u.health.runRound(context.Background(), roundPeriodic)
	afterSecondAfterReadd := selectAddrs(t, u, testSelectSampleCount, nil)
	assert.Zero(t, afterSecondAfterReadd[srvA.addr])
	assert.Equal(t, testSelectSampleCount, afterSecondAfterReadd[srvB.addr])
}

func TestUpstreamHealth_RefreshFailOpenWindow(t *testing.T) {
	t.Run("removing last healthy endpoint never exposes an all-unavailable window after rebuild", func(t *testing.T) {
		srvA := newHealthProbeServer(t, http.StatusOK)
		srvB := newHealthProbeServer(t, http.StatusServiceUnavailable)

		const longInterval = 5 * time.Second
		bifrost := newHealthTestBifrost(t, 0, time.Second)
		u, err := newUpstream(bifrost, config.UpstreamOptions{
			ID:       "window-enter",
			Balancer: config.BalancerOptions{Type: "round_robin"},
			HealthCheck: config.HealthCheckOptions{
				Active: config.ActiveHealthOptions{
					Path:     testHealthPath,
					Interval: longInterval,
					Timeout:  200 * time.Millisecond,
				},
			},
			Targets: []config.TargetOptions{
				{Target: srvA.addr, Weight: 1},
				{Target: srvB.addr, Weight: 1},
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = u.Close() })

		addrB, err := net.ResolveTCPAddr("tcp", srvB.addr)
		require.NoError(t, err)

		entered := make(chan struct{})
		release := make(chan struct{})
		u.afterRebuild = func() {
			close(entered)
			<-release
		}

		done := make(chan error, 1)
		go func() {
			done <- u.refreshEndpoints([]provider.DiscoveryResult{
				{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
			})
		}()

		<-entered
		unavailable := 0
		for range testSelectSampleCount {
			_, selErr := u.Balancer().Select(context.Background(), nil)
			if errors.Is(selErr, balancer.ErrNotAvailable) {
				unavailable++
			}
		}
		close(release)
		require.NoError(t, <-done)
		assert.Zero(t, unavailable, "selections after rebuild must not fail while entering fail-open")
	})

	t.Run("adding healthy endpoint never exits fail-open before rebuild publishes it", func(t *testing.T) {
		srvA := newHealthProbeServer(t, http.StatusOK)
		srvB := newHealthProbeServer(t, http.StatusServiceUnavailable)

		const longInterval = 5 * time.Second
		bifrost := newHealthTestBifrost(t, 0, time.Second)
		u, err := newUpstream(bifrost, config.UpstreamOptions{
			ID:       "window-exit",
			Balancer: config.BalancerOptions{Type: "round_robin"},
			HealthCheck: config.HealthCheckOptions{
				Active: config.ActiveHealthOptions{
					Path:     testHealthPath,
					Interval: longInterval,
					Timeout:  200 * time.Millisecond,
				},
			},
			Targets: []config.TargetOptions{
				{Target: srvB.addr, Weight: 1},
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = u.Close() })

		addrA, err := net.ResolveTCPAddr("tcp", srvA.addr)
		require.NoError(t, err)
		addrB, err := net.ResolveTCPAddr("tcp", srvB.addr)
		require.NoError(t, err)

		entered := make(chan struct{})
		release := make(chan struct{})
		u.beforeStore = func() {
			close(entered)
			<-release
		}

		done := make(chan error, 1)
		go func() {
			done <- u.refreshEndpoints([]provider.DiscoveryResult{
				{Target: srvA.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrA, 1)}},
				{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
			})
		}()

		<-entered
		unavailable := 0
		for range testSelectSampleCount {
			_, selErr := u.Balancer().Select(context.Background(), nil)
			if errors.Is(selErr, balancer.ErrNotAvailable) {
				unavailable++
			}
		}
		close(release)
		require.NoError(t, <-done)
		assert.Zero(
			t,
			unavailable,
			"selections before balancer Store must stay fail-open until healthy endpoint is published",
		)
	})
}

func TestUpstreamHealth_SurvivingEndpointKeepsCountOnRefresh(t *testing.T) {
	srvA := newHealthProbeServer(t, http.StatusOK)
	srvB := newHealthProbeServer(t, http.StatusOK)

	const longInterval = 5 * time.Second
	const failThreshold = 3
	bifrost := newHealthTestBifrost(t, 0, time.Second)
	u, err := newUpstream(bifrost, config.UpstreamOptions{
		ID:       "surviving-keeps-count",
		Balancer: config.BalancerOptions{Type: "round_robin"},
		HealthCheck: config.HealthCheckOptions{
			Active: config.ActiveHealthOptions{
				Path:             testHealthPath,
				Interval:         longInterval,
				Timeout:          200 * time.Millisecond,
				FailureThreshold: new(failThreshold),
				SuccessThreshold: new(1),
			},
		},
		Targets: []config.TargetOptions{
			{Target: srvA.addr, Weight: 1},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = u.Close() })

	// A fails twice (< threshold 3).
	srvA.status.Store(http.StatusServiceUnavailable)
	u.health.runRound(context.Background(), roundPeriodic)
	u.health.runRound(context.Background(), roundPeriodic)
	beforeRefresh := selectAddrs(t, u, testDefaultThreshold, nil)
	assert.Equal(t, testDefaultThreshold, beforeRefresh[srvA.addr])

	// Refresh adds B while A remains in the endpoint set.
	addrA, err := net.ResolveTCPAddr("tcp", srvA.addr)
	require.NoError(t, err)
	addrB, err := net.ResolveTCPAddr("tcp", srvB.addr)
	require.NoError(t, err)
	err = u.refreshEndpoints([]provider.DiscoveryResult{
		{Target: srvA.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrA, 1)}},
		{Target: srvB.addr, Weight: 1, Nodes: []provider.Instancer{provider.NewInstance(addrB, 1)}},
	})
	require.NoError(t, err)

	// One more failure on A reaches 3 and marks A unhealthy.
	u.health.runRound(context.Background(), roundPeriodic)
	afterThirdFail := selectAddrs(t, u, testSelectSampleCount, nil)
	assert.Zero(t, afterThirdFail[srvA.addr], "surviving endpoint must retain consecutive failures across refresh")
	assert.Equal(t, testSelectSampleCount, afterThirdFail[srvB.addr])
}
