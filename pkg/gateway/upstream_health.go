package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nite-coder/bifrost/internal/pkg/safety"
	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/log"
	"github.com/nite-coder/bifrost/pkg/target"
)

const maxHealthBodyDrainBytes = 4096

type roundMode int

const (
	roundInitial roundMode = iota
	roundPeriodic
)

type endpointHealthCounts struct {
	failures  int
	successes int
}

type healthEvaluation struct {
	nextHealthy bool
	changed     bool
	failures    int
}

type probeResult struct {
	ep          *target.Endpoint
	ok          bool
	reason      string
	nextHealthy bool
	changed     bool
	failures    int
}

type activeChecker struct {
	upstream         *Upstream
	options          config.ActiveHealthOptions
	method           string
	path             string
	failureThreshold int
	successThreshold int
	client           *http.Client
	failOpen         atomic.Bool
	mu               sync.Mutex
	counts           map[string]*endpointHealthCounts
	cancel           context.CancelFunc
	done             chan struct{}
}

func newActiveChecker(upstream *Upstream, opts config.ActiveHealthOptions) *activeChecker {
	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = http.MethodGet
	}

	failureThreshold := 1
	if opts.FailureThreshold != nil && *opts.FailureThreshold >= 1 {
		failureThreshold = *opts.FailureThreshold
	}

	successThreshold := 1
	if opts.SuccessThreshold != nil && *opts.SuccessThreshold >= 1 {
		successThreshold = *opts.SuccessThreshold
	}

	return &activeChecker{
		upstream:         upstream,
		options:          opts,
		method:           method,
		path:             opts.Path,
		failureThreshold: failureThreshold,
		successThreshold: successThreshold,
		client: &http.Client{
			Timeout:   opts.Timeout,
			Transport: &http.Transport{},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		counts: make(map[string]*endpointHealthCounts),
	}
}

func (c *activeChecker) start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.done = make(chan struct{})

	go safety.Go(ctx, func() {
		defer close(c.done)
		ticker := time.NewTicker(c.options.Interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.runRound(ctx, roundPeriodic)
			}
		}
	})
}

func (c *activeChecker) stop() {
	if c.cancel != nil {
		c.cancel()
	}
	if c.done != nil {
		<-c.done
	}
	if c.client != nil {
		c.client.CloseIdleConnections()
	}
}

func (c *activeChecker) runRound(ctx context.Context, mode roundMode) {
	endpoints := c.upstream.Endpoints()
	results := make([]probeResult, len(endpoints))

	var wg sync.WaitGroup
	for i, ep := range endpoints {
		wg.Add(1)
		go func(idx int, endpoint *target.Endpoint) {
			defer wg.Done()
			ok, reason := c.checkEndpoint(ctx, endpoint.Address)
			results[idx] = probeResult{
				ep:     endpoint,
				ok:     ok,
				reason: reason,
			}
		}(i, ep)
	}
	wg.Wait()

	// Lock order must match refreshEndpoints: upstream.mu before checker.mu.
	c.upstream.mu.RLock()
	defer c.upstream.mu.RUnlock()

	current := c.upstream.flattenEndpoints()

	c.mu.Lock()
	defer c.mu.Unlock()

	if ctx.Err() != nil {
		return
	}

	currentByAddr := make(map[string]*target.Endpoint, len(current))
	nextHealthyByAddr := make(map[string]bool, len(current))
	for _, ep := range current {
		currentByAddr[ep.Address] = ep
		nextHealthyByAddr[ep.Address] = ep.State.IsActiveHealthy()
	}
	c.pruneCountsLocked(currentByAddr)

	activeResults := make([]probeResult, 0, len(results))
	for _, res := range results {
		cur, exists := currentByAddr[res.ep.Address]
		if !exists || cur.State != res.ep.State {
			continue
		}
		eval := c.evaluateResult(res, mode)
		res.nextHealthy = eval.nextHealthy
		res.changed = eval.changed
		res.failures = eval.failures
		nextHealthyByAddr[res.ep.Address] = eval.nextHealthy
		activeResults = append(activeResults, res)
	}

	allUnhealthy := len(current) > 0
	for _, healthy := range nextHealthyByAddr {
		if healthy {
			allUnhealthy = false
			break
		}
	}

	if allUnhealthy {
		c.enterFailOpen(ctx, len(current))
	}
	for _, res := range activeResults {
		c.commitResult(ctx, res)
	}
	if !allUnhealthy {
		c.exitFailOpen(ctx, len(current))
	}
}

func allEndpointsUnhealthy(endpoints []*target.Endpoint) bool {
	if len(endpoints) == 0 {
		return false
	}
	for _, ep := range endpoints {
		if ep.State.IsActiveHealthy() {
			return false
		}
	}
	return true
}

func (c *activeChecker) enterFailOpenIfAllUnhealthy(ctx context.Context, endpoints []*target.Endpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if allEndpointsUnhealthy(endpoints) {
		c.enterFailOpen(ctx, len(endpoints))
	}
}

func (c *activeChecker) reconcileAfterRebuild(ctx context.Context, endpoints []*target.Endpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()

	currentByAddr := make(map[string]*target.Endpoint, len(endpoints))
	for _, ep := range endpoints {
		currentByAddr[ep.Address] = ep
	}
	c.pruneCountsLocked(currentByAddr)

	if !allEndpointsUnhealthy(endpoints) {
		c.exitFailOpen(ctx, len(endpoints))
	}
}

func (c *activeChecker) pruneCountsLocked(currentByAddr map[string]*target.Endpoint) {
	for addr := range c.counts {
		if _, ok := currentByAddr[addr]; !ok {
			delete(c.counts, addr)
		}
	}
}

func (c *activeChecker) checkEndpoint(ctx context.Context, address string) (bool, string) {
	targetURL, err := c.buildCheckURL(address)
	if err != nil {
		return false, err.Error()
	}

	req, err := http.NewRequestWithContext(ctx, c.method, targetURL, nil)
	if err != nil {
		return false, err.Error()
	}

	resp, err := c.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return false, "timeout"
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return false, "timeout"
		}
		return false, err.Error()
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHealthBodyDrainBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return true, ""
	}
	return false, fmt.Sprintf("status %d", resp.StatusCode)
}

func (c *activeChecker) buildCheckURL(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		if c.options.Port <= 0 {
			return "", err
		}
		host = address
	}
	if c.options.Port > 0 {
		port = strconv.Itoa(c.options.Port)
	}
	return "http://" + net.JoinHostPort(host, port) + c.path, nil
}

func (c *activeChecker) evaluateResult(res probeResult, mode roundMode) healthEvaluation {
	ep := res.ep

	cnt, exists := c.counts[ep.Address]
	if !exists {
		cnt = &endpointHealthCounts{}
		c.counts[ep.Address] = cnt
	}

	wasHealthy := ep.State.IsActiveHealthy()

	if mode == roundInitial {
		if res.ok {
			cnt.failures = 0
			cnt.successes = 1
			return healthEvaluation{nextHealthy: true, changed: !wasHealthy}
		}
		cnt.failures = 1
		cnt.successes = 0
		return healthEvaluation{nextHealthy: false, changed: wasHealthy, failures: cnt.failures}
	}

	if res.ok {
		cnt.failures = 0
		cnt.successes++
		if !wasHealthy && cnt.successes >= c.successThreshold {
			return healthEvaluation{nextHealthy: true, changed: true}
		}
		return healthEvaluation{nextHealthy: wasHealthy}
	}

	cnt.successes = 0
	cnt.failures++
	if wasHealthy && cnt.failures >= c.failureThreshold {
		return healthEvaluation{nextHealthy: false, changed: true, failures: cnt.failures}
	}
	return healthEvaluation{nextHealthy: wasHealthy, failures: cnt.failures}
}

func (c *activeChecker) commitResult(ctx context.Context, res probeResult) {
	if !res.changed {
		return
	}

	res.ep.State.SetActiveHealthy(res.nextHealthy)
	if res.nextHealthy {
		slog.Log(ctx, log.LevelNotice, "upstream endpoint marked healthy",
			slog.String("upstream_id", c.upstream.options.ID),
			slog.String("target", res.ep.Address),
		)
		return
	}

	slog.WarnContext(ctx, "upstream endpoint marked unhealthy",
		slog.String("upstream_id", c.upstream.options.ID),
		slog.String("target", res.ep.Address),
		slog.String("reason", res.reason),
		slog.Int("consecutive_failures", res.failures),
	)
}

func (c *activeChecker) enterFailOpen(ctx context.Context, endpointCount int) {
	if !c.failOpen.Swap(true) {
		slog.WarnContext(ctx, "all endpoints failed active health check, sending to all",
			slog.String("upstream_id", c.upstream.options.ID),
			slog.Int("endpoints", endpointCount),
		)
	}
}

func (c *activeChecker) exitFailOpen(ctx context.Context, endpointCount int) {
	if c.failOpen.Swap(false) {
		slog.Log(ctx, log.LevelNotice, "upstream endpoint recovered, exiting fail-open mode",
			slog.String("upstream_id", c.upstream.options.ID),
			slog.Int("endpoints", endpointCount),
		)
	}
}
