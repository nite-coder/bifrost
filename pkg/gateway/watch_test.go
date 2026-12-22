package gateway

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
)

const envWatchHelper = "BIFROST_WATCH_HELPER_CONFIG"

// TestWatchHelperProcess isn't a real test. It runs a gateway in a child process until the child gets SIGTERM.
func TestWatchHelperProcess(t *testing.T) {
	path := os.Getenv(envWatchHelper)
	if path == "" {
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	options, err := config.Load(path)
	require.NoError(t, err)
	require.NoError(t, Run(options))
}

// outputLines holds what a child process has written so far.
type outputLines struct {
	lines []string
	mu    sync.Mutex
}

func (o *outputLines) count(part string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	count := 0
	for _, line := range o.lines {
		if strings.Contains(line, part) {
			count++
		}
	}
	return count
}

func (o *outputLines) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.lines, "\n")
}

func watchedRoutes(paths ...string) string {
	var b strings.Builder
	b.WriteString("routes:\n")
	for i, path := range paths {
		fmt.Fprintf(&b, "  r%d:\n    paths:\n      - %s\n    service_id: backend\n", i, path)
	}
	return b.String()
}

// mainExtras adds to the main file what a gateway could write into after loading: maps with several entries, a
// service without a protocol, upstream health checks, and middlewares both inline and referenced.
func mainExtras(backend string) string {
	return fmt.Sprintf(`  no_protocol:
    url: http://checked
    middlewares:
      - use: shared
middlewares:
  shared:
    type: cors
    params:
      allow_origins: ["*"]
upstreams:
  checked:
    targets:
      - target: "%s"
    health_check:
      passive:
        max_fails: 3
        fail_timeout: 10s
      active:
        path: /health
        interval: 2s
        timeout: 1s
routes:
  via_upstream:
    paths: [/upstream]
    service_id: no_protocol
    middlewares:
      - use: shared
      - type: cors
        params:
          allow_origins: ["*"]
`, strings.TrimPrefix(backend, "http://"))
}

// startWatchedGateway runs a gateway whose routes come from a watched provider file. extras may add to the main file,
// starting inside its services section.
func startWatchedGateway(t *testing.T, extras func(backend string) string) (baseURL, routesFile string, output *outputLines) {
	t.Helper()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	dir := t.TempDir()
	providers := filepath.Join(dir, "providers")
	require.NoError(t, os.Mkdir(providers, 0o700))
	routesFile = filepath.Join(providers, "routes.yaml")
	require.NoError(t, os.WriteFile(routesFile, []byte(watchedRoutes("/old")), 0o600))

	port := reserveLoopbackPort(t)
	mainFile := filepath.Join(dir, "config.yaml")
	extra := ""
	if extras != nil {
		extra = extras(backend.URL)
	}
	require.NoError(t, os.WriteFile(mainFile, fmt.Appendf(nil, `
watch: true
providers:
  file:
    enabled: true
    paths:
      - %s
servers:
  web:
    bind: "127.0.0.1:%s"
services:
  backend:
    url: %s
%s`, providers, port, backend.URL, extra), 0o600))

	/* #nosec G204, G702 */
	cmd := exec.Command(os.Args[0], "-test.run=^TestWatchHelperProcess$")
	cmd.Env = append(os.Environ(), envWatchHelper+"="+mainFile)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = cmd.Stdout
	require.NoError(t, cmd.Start())

	output = &outputLines{}
	read := make(chan struct{})
	go func() {
		defer close(read)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			output.mu.Lock()
			output.lines = append(output.lines, scanner.Text())
			output.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-read:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			<-read
		}
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(output.String())
		}
	})

	baseURL = "http://127.0.0.1:" + port
	requireStatus(t, baseURL+"/old", http.StatusOK)
	return baseURL, routesFile, output
}

func requireStatus(t *testing.T, url string, status int) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	require.Eventually(t, func() bool {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			return false
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == status
	}, 10*time.Second, 50*time.Millisecond, "%s did not answer %d", url, status)
}

func TestWatch_RouteAddedToProviderFile(t *testing.T) {
	baseURL, routesFile, output := startWatchedGateway(t, nil)

	require.NoError(t, os.WriteFile(routesFile, []byte(watchedRoutes("/old", "/new")), 0o600))

	requireStatus(t, baseURL+"/new", http.StatusOK)
	assert.Eventually(t, func() bool {
		return output.count(`msg="bifrost is reloaded successfully" isReloaded=true`) == 1
	}, 5*time.Second, 50*time.Millisecond)
}

func TestWatch_UnchangedSaveKeepsTheEngine(t *testing.T) {
	baseURL, routesFile, output := startWatchedGateway(t, mainExtras)
	requireStatus(t, baseURL+"/upstream", http.StatusOK)

	require.NoError(t, os.WriteFile(routesFile, []byte("# a comment\n\n"+watchedRoutes("/old")), 0o600))

	assert.Eventually(t, func() bool {
		return output.count(`level=INFO msg="bifrost config is unchanged, reload skipped"`) == 1
	}, 10*time.Second, 50*time.Millisecond)
	assert.Zero(t, output.count("reloaded successfully"))
	requireStatus(t, baseURL+"/old", http.StatusOK)
}

// writeRichConfig writes a main file that uses the parts of the options a gateway could write into after loading.
func writeRichConfig(t *testing.T, path, port, comment string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `%s
servers:
  web:
    bind: "127.0.0.1:%s"
    middlewares:
      - use: shared
middlewares:
  shared:
    type: cors
    params:
      allow_origins: ["*"]
upstreams:
  checked:
    targets:
      - target: "127.0.0.1:1"
      - target: "127.0.0.1:2"
    health_check:
      passive:
        max_fails: 3
        fail_timeout: 10s
      active:
        path: /health
        interval: 1h
        timeout: 1s
services:
  no_protocol:
    url: http://checked
    middlewares:
      - use: shared
  direct:
    url: http://127.0.0.1:1
    protocol: http
    middlewares:
      - type: cors
        params:
          allow_origins: ["*"]
routes:
  first:
    paths: [/first]
    service_id: " no_protocol "
    middlewares:
      - use: shared
      - type: cors
        params:
          allow_origins: ["*"]
  second:
    paths: [/second]
    service_id: direct
`, comment, port), 0o600))
}

func TestSameOptions_AfterGatewayWasBuilt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	port := reserveLoopbackPort(t)
	writeRichConfig(t, path, port, "")

	options, err := config.Load(path)
	require.NoError(t, err)

	for name, mode := range map[string]BifrostMode{"start": ModeNormal, "reload": ModeReload} {
		t.Run(name, func(t *testing.T) {
			bifrost, err := NewBifrost(options, mode)
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = bifrost.ShutdownNow(context.Background())
			})

			saved, err := config.Load(path)
			require.NoError(t, err)
			assert.True(t, sameOptions(saved, *bifrost.options))
		})
	}
}

func TestSameOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	port := reserveLoopbackPort(t)
	writeRichConfig(t, path, port, "")
	load := func() config.Options {
		options, err := config.Load(path)
		require.NoError(t, err)
		return options
	}
	original := load()

	t.Run("a comment and shifted lines in the main file are no change", func(t *testing.T) {
		writeRichConfig(t, path, port, "# a comment\n\n\n")
		defer writeRichConfig(t, path, port, "")
		assert.True(t, sameOptions(original, load()))
	})

	t.Run("map order is no change", func(t *testing.T) {
		for range 50 {
			require.True(t, sameOptions(original, load()))
		}
	})

	for name, change := range map[string]func(o *config.Options){
		"route added": func(o *config.Options) {
			o.Routes = append(o.Routes, &config.RouteOptions{ID: "third"})
		},
		"route removed":      func(o *config.Options) { o.Routes = o.Routes[:1] },
		"route order":        func(o *config.Options) { slices.Reverse(o.Routes) },
		"route id":           func(o *config.Options) { o.Routes[0].ID = "other" },
		"route match":        func(o *config.Options) { o.Routes[0].Route = "other" },
		"route service":      func(o *config.Options) { o.Routes[0].ServiceID = "direct" },
		"route methods":      func(o *config.Options) { o.Routes[0].Methods = []string{"GET"} },
		"route paths":        func(o *config.Options) { o.Routes[0].Paths[0] = "/other" },
		"route servers":      func(o *config.Options) { o.Routes[0].Servers = []string{"web"} },
		"route tags":         func(o *config.Options) { o.Routes[0].Tags = []string{"tag"} },
		"middleware use":     func(o *config.Options) { o.Routes[0].Middlewares[0].Use = "other" },
		"middleware type":    func(o *config.Options) { o.Routes[0].Middlewares[1].Type = "other" },
		"middleware params":  func(o *config.Options) { o.Routes[0].Middlewares[1].Params = map[string]any{} },
		"middleware removed": func(o *config.Options) { o.Routes[0].Middlewares = o.Routes[0].Middlewares[:1] },
		"resolver skipped":   func(o *config.Options) { o.SkipResolver = true },
	} {
		t.Run(name, func(t *testing.T) {
			changed := load()
			change(&changed)
			assert.False(t, sameOptions(original, changed))
		})
	}
}

// A field the comparison cannot see is a change the watch silently drops.
func TestSameOptions_SeesEveryField(t *testing.T) {
	// RoutesMap is the parse tree behind Routes, with line numbers and comments.
	skipped := map[string]bool{"RoutesMap": true}

	for field := range reflect.TypeFor[config.Options]().Fields() {
		if !field.IsExported() || skipped[field.Name] {
			continue
		}
		t.Run(field.Name, func(t *testing.T) {
			var changed config.Options
			setNonZero(t, reflect.ValueOf(&changed).Elem().FieldByIndex(field.Index))
			assert.False(t, sameOptions(config.Options{}, changed))
		})
	}
}

func setNonZero(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.String:
		v.SetString("x")
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.Zero(v.Type().Key()), reflect.Zero(v.Type().Elem()))
	case reflect.Struct:
		setNonZero(t, v.Field(0))
	default:
		t.Fatalf("no non-zero value for %s", v.Type())
	}
}
