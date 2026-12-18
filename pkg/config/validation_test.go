package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/middleware/cors"
	"github.com/nite-coder/bifrost/pkg/resolver"
	"github.com/nite-coder/bifrost/pkg/router"
)

func TestMain(m *testing.M) {
	_ = cors.Init()
	dnsResolver, _ = resolver.NewResolver(resolver.Options{})
	_ = m.Run()
}

func TestValidateProviders(t *testing.T) {
	t.Run("file provider", func(t *testing.T) {
		options := NewOptions()

		options.Providers.File.Enabled = true
		err := validateProviders(options)
		require.Error(t, err)
	})

	t.Run("nacos config provider", func(t *testing.T) {
		options := NewOptions()

		options.Providers.Nacos.Config.Enabled = true
		err := validateProviders(options)
		require.Error(t, err)

		options.Providers.Nacos.Config.Endpoints = []string{
			"http://localhost:8848",
		}

		options.Providers.Nacos.Config.Files = []*File{
			{
				DataID: "abc.yaml",
			},
		}

		err = validateProviders(options)
		require.NoError(t, err)
	})

	t.Run("nacos discovery provider", func(t *testing.T) {
		options := NewOptions()

		options.Providers.Nacos.Discovery.Enabled = true
		err := validateProviders(options)
		require.Error(t, err)

		options.Providers.Nacos.Discovery.Endpoints = []string{
			"http://localhost:8848",
		}

		err = validateProviders(options)
		require.NoError(t, err)
	})
}

func TestValidateRoutes(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		options := NewOptions()

		options.Services["aa"] = ServiceOptions{
			URL: "http://test1/hello",
		}

		route1 := RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route1)

		route2 := RouteOptions{
			ID:        "route2",
			Paths:     []string{"= /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route2)

		route3 := RouteOptions{
			ID:        "route3",
			Methods:   []string{"GET"},
			Paths:     []string{"^~ /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route3)

		route4 := RouteOptions{
			ID:        "route4",
			Paths:     []string{"~ /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route4)

		route5 := RouteOptions{
			ID:        "route5",
			Paths:     []string{"~* /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route5)

		err := validateRoutes(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("service not found", func(t *testing.T) {
		options := NewOptions()
		route1 := RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "test1",
		}
		options.Routes = append(options.Routes, &route1)

		err := validateRoutes(options, ModeFull)
		assert.ErrorContains(t, err, "service 'test1' not found for route ID: route1")
	})

	t.Run("ignore service", func(t *testing.T) {
		options := NewOptions()
		route1 := RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "_",
		}
		options.Routes = append(options.Routes, &route1)

		err := validateRoutes(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("duplicate routes1", func(t *testing.T) {
		options := NewOptions()

		options.Services["aa"] = ServiceOptions{
			URL: "http://test1/hello",
		}

		options.Servers["apiv1"] = ServerOptions{}

		test1 := &RouteOptions{
			ID:        "test1",
			Paths:     []string{"/hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, test1)

		test2 := &RouteOptions{
			ID:        "test2",
			Methods:   []string{"GET"},
			Paths:     []string{"/hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, test2)

		err := validateRoutes(options, ModeFull)
		assert.ErrorIs(t, err, router.ErrAlreadyExists)
	})

	t.Run("duplicate routes2", func(t *testing.T) {
		options := NewOptions()

		options.Servers["apiv1"] = ServerOptions{}

		options.Services["aa"] = ServiceOptions{
			URL: "http://test1/hello",
		}

		test1 := &RouteOptions{
			ID:        "test1",
			Methods:   []string{"GET", "POST"},
			Paths:     []string{"= /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, test1)

		test2 := &RouteOptions{
			ID:        "test2",
			Methods:   []string{"GET", "POST"},
			Paths:     []string{"= /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, test2)

		err := validateRoutes(options, ModeFull)
		assert.ErrorIs(t, err, router.ErrAlreadyExists)
	})

	t.Run("two servers", func(t *testing.T) {
		options := NewOptions()

		options.Servers["apiv1"] = ServerOptions{}
		options.Servers["apiv2"] = ServerOptions{}

		options.Services["aa"] = ServiceOptions{
			URL: "http://test1/hello",
		}

		route1 := RouteOptions{
			ID:        "route1",
			Servers:   []string{"apiv1"},
			Paths:     []string{"/hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route1)

		route2 := RouteOptions{
			ID:        "route2",
			Servers:   []string{"apiv2"},
			Paths:     []string{"^~ /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route2)

		err := validateRoutes(options, ModeFull)
		require.NoError(t, err)

		route3 := RouteOptions{
			ID:        "route3",
			Servers:   []string{"apiv2"},
			Paths:     []string{"^~ /hello"},
			ServiceID: "aa",
		}
		options.Routes = append(options.Routes, &route3)

		err = validateRoutes(options, ModeFull)
		assert.ErrorIs(t, err, router.ErrAlreadyExists)
	})

	t.Run("middlewares", func(t *testing.T) {
		options := NewOptions()
		route1 := &RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "test1",
		}
		options.Routes = append(options.Routes, route1)

		service := ServiceOptions{
			ID:  "test1",
			URL: "http://localhost:8888",
		}

		corsMiddleware := MiddlwareOptions{
			ID:   "cors",
			Type: "cors",
		}

		route1.Middlewares = append(route1.Middlewares, corsMiddleware)

		options.Services["test1"] = service

		err := validateRoutes(options, ModeFull)
		require.NoError(t, err)

		noMiddleware := MiddlwareOptions{
			ID:  "no",
			Use: "no",
		}

		route1.Middlewares = append(route1.Middlewares, noMiddleware)

		err = validateRoutes(options, ModeFull)
		require.Error(t, err)
	})
}

func TestValidateMiddlewares(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		options := NewOptions()

		options.Middlewares["cors_id"] = MiddlwareOptions{
			Type: "cors",
		}
		err := validateMiddlewares(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("not found middleware", func(t *testing.T) {
		options := NewOptions()

		options.Middlewares["cors_id"] = MiddlwareOptions{
			Type: "cors11",
		}
		err := validateMiddlewares(options, ModeFull)
		require.Error(t, err)
	})

	t.Run("cannot run as use mode", func(t *testing.T) {
		options := NewOptions()

		options.Middlewares["cors_id"] = MiddlwareOptions{
			Use: "cors",
		}
		err := validateMiddlewares(options, ModeFull)
		require.Error(t, err)
	})
}

func TestValidateServer(t *testing.T) {
	t.Run("bind", func(t *testing.T) {
		options := NewOptions()

		server := ServerOptions{
			Bind: "",
		}

		options.Servers["apiv1"] = server

		err := validateServers(options, ModeFull)
		assert.ErrorContains(t, err, "bind cannot be empty for server ID: apiv1")
	})

	t.Run("client ip", func(t *testing.T) {
		options := NewOptions()

		server := ServerOptions{
			Bind: ":8080",
			TrustedCIDRS: []string{
				"0.0.0.0/0",
				"192.168.0.10/32",
			},
		}

		options.Servers["apiv1"] = server

		err := validateServers(options, ModeFull)
		require.NoError(t, err)

		server = ServerOptions{
			Bind: ":8080",
			TrustedCIDRS: []string{
				"192.168.0.1",
			},
		}

		options.Servers["apiv1"] = server

		err = validateServers(options, ModeFull)
		require.Error(t, err)
	})

	t.Run("access log", func(t *testing.T) {
		options := NewOptions()

		options.AccessLogs["mylog"] = AccessLogOptions{
			Output: "stdout",
		}

		server := ServerOptions{
			Bind:        ":8080",
			AccessLogID: "mylog",
		}

		options.Servers["apiv1"] = server

		err := validateServers(options, ModeFull)
		require.NoError(t, err)

		server = ServerOptions{
			Bind:        ":8080",
			AccessLogID: "mylog1",
		}

		options.Servers["apiv1"] = server

		err = validateServers(options, ModeFull)
		require.Error(t, err)
	})

	t.Run("middlewares", func(t *testing.T) {
		options := NewOptions()

		server := ServerOptions{
			Bind: ":8080",
		}

		corsMiddleware := MiddlwareOptions{
			ID:   "cors",
			Type: "cors",
		}

		server.Middlewares = append(server.Middlewares, corsMiddleware)

		options.Servers["apiv1"] = server

		err := validateServers(options, ModeFull)
		require.NoError(t, err)

		noMiddleware := MiddlwareOptions{
			ID:  "aaa",
			Use: "aaa",
		}

		server.Middlewares = append(server.Middlewares, noMiddleware)

		options.Servers["apiv1"] = server

		err = validateServers(options, ModeFull)
		require.Error(t, err)
	})
}

func TestValidateService(t *testing.T) {
	t.Run("service url with ip", func(t *testing.T) {
		options := NewOptions()
		route1 := &RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "test1",
		}
		options.Routes = append(options.Routes, route1)

		options.Services["test1"] = ServiceOptions{
			URL: "http://10.1.2.16:8088",
		}

		err := validateServices(options, ModeFull)
		require.NoError(t, err)

		options.SkipResolver = true
		err = validateServices(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("service url with domain", func(t *testing.T) {
		options := NewOptions()
		route1 := &RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "test1",
		}
		options.Routes = append(options.Routes, route1)

		options.Services["test1"] = ServiceOptions{
			URL: "http://google.com",
		}

		err := validateServices(options, ModeFull)
		require.NoError(t, err)

		options.SkipResolver = true
		err = validateServices(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("service url localhost", func(t *testing.T) {
		options := NewOptions()
		route1 := &RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "test1",
		}
		options.Routes = append(options.Routes, route1)

		options.Services["test1"] = ServiceOptions{
			URL: "http://localhost:8888",
		}

		err := validateServices(options, ModeFull)
		require.NoError(t, err)

		options.SkipResolver = true
		err = validateServices(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("service url no upstream", func(t *testing.T) {
		options := NewOptions()

		options.Services["service1"] = ServiceOptions{
			URL: "http://test1/hello",
		}

		err := validateServices(options, ModeFull)
		require.Error(t, err)

		options.SkipResolver = true
		err = validateServices(options, ModeFull)
		require.Error(t, err)
	})

	t.Run("middlewares", func(t *testing.T) {
		options := NewOptions()
		route1 := &RouteOptions{
			ID:        "route1",
			Paths:     []string{"/hello"},
			ServiceID: "test1",
		}
		options.Routes = append(options.Routes, route1)

		service := ServiceOptions{
			ID:  "test1",
			URL: "http://localhost:8888",
		}

		corsMiddleware := MiddlwareOptions{
			ID:   "cors",
			Type: "cors",
		}

		service.Middlewares = append(service.Middlewares, corsMiddleware)

		options.Services["test1"] = service

		err := validateServices(options, ModeFull)
		require.NoError(t, err)

		noMiddleware := MiddlwareOptions{
			ID:  "no",
			Use: "no",
		}

		service.Middlewares = append(service.Middlewares, noMiddleware)
		options.Services["test1"] = service

		err = validateServices(options, ModeFull)
		require.Error(t, err)
	})
}

func TestValidateUpstream(t *testing.T) {
	t.Run("upstream target with ip", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Targets: []TargetOptions{
				{
					Target: "10.1.2.250:8088",
				},
				{
					Target: "10.1.1.1",
				},
			},
		}

		err := validateUpstreams(options, ModeFull)
		require.NoError(t, err)

		options.SkipResolver = true
		err = validateUpstreams(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("upstream target with domain", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Targets: []TargetOptions{
				{
					Target: "google.com",
				},
				{
					Target: "github.com",
				},
			},
		}

		err := validateUpstreams(options, ModeFull)
		require.NoError(t, err)

		options.SkipResolver = true
		err = validateUpstreams(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("upstream target with localhost", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Targets: []TargetOptions{
				{
					Target: "localhost:999",
				},
				{
					Target: "localhost",
				},
				// TODO: support ipv6
				// {
				// 	Target: "[::1]:999",
				// },
			},
		}

		err := validateUpstreams(options, ModeFull)
		require.NoError(t, err)

		options.SkipResolver = true
		err = validateUpstreams(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("target with local hostname", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Targets: []TargetOptions{
				{
					Target: "dev1:999",
				},
				{
					Target: "dev2",
				},
			},
		}

		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)

		options.SkipResolver = true
		err = validateUpstreams(options, ModeFull)
		require.NoError(t, err)
	})
}

func TestValidateMetrics(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		options := NewOptions()

		options.Metrics.Prometheus.Enabled = true
		options.Metrics.Prometheus.ServerID = "test"

		options.Servers["test"] = ServerOptions{
			ID:   "test",
			Bind: ":8080",
		}

		err := validateMetrics(options, ModeFull)
		require.NoError(t, err)
	})

	t.Run("no server id", func(t *testing.T) {
		options := NewOptions()

		options.Metrics.Prometheus.Enabled = true
		options.Metrics.Prometheus.ServerID = "test"

		err := validateMetrics(options, ModeFull)
		assert.ErrorContains(t, err, "server_id 'test' not found for prometheus")
	})
}

func TestValidateTracing(t *testing.T) {
	options := NewOptions()

	options.Tracing.Enabled = true
	options.Tracing.ServiceName = "bifrost"
	options.Tracing.Propagators = append(options.Tracing.Propagators, "tracecontext", "baggage")

	err := validateTracing(options.Tracing)
	require.NoError(t, err)
}

func TestValidateResolver(t *testing.T) {
	options := NewOptions()
	err := validateResolver(options)
	require.NoError(t, err)

	options.Resolver.Order = []string{"last", "a", "cname"}
	err = validateResolver(options)
	require.NoError(t, err)

	options.Resolver.Order = []string{"srv"}
	err = validateResolver(options)
	require.Error(t, err)

	options.Resolver.Hostsfile = "/not/exists"
	err = validateResolver(options)
	require.Error(t, err)
}

func TestConfigDNS(t *testing.T) {
	options := NewOptions()

	options.Servers["srv"] = ServerOptions{
		Bind: ":80",
	}

	options.Services["hello"] = ServiceOptions{
		URL: "http://www.google.com:8001",
	}

	options.Upstreams["test"] = UpstreamOptions{
		Targets: []TargetOptions{
			{
				Target: "www.google.com:8000",
			},
			{
				Target: "www.google.com",
			},
		},
	}

	err := ValidateConfig(options, ModeFull)
	require.NoError(t, err)

	options.Upstreams["test"] = UpstreamOptions{
		Targets: []TargetOptions{
			{
				Target: "www.google.com123",
			},
		},
	}

	err = ValidateConfig(options, ModeFull)
	assert.ErrorIs(t, err, resolver.ErrNotFound)
}

func TestValidateLogging(t *testing.T) {
	t.Run("valid levels", func(t *testing.T) {
		for _, level := range []string{"", "debug", "info", "warn", "error", "DEBUG", "INFO"} {
			err := validateLogging(LoggingOptions{Level: level})
			require.NoError(t, err, "level: %s", level)
		}
	})

	t.Run("invalid level", func(t *testing.T) {
		err := validateLogging(LoggingOptions{Level: "invalid"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported logging level")
	})

	t.Run("valid handlers", func(t *testing.T) {
		for _, handler := range []string{"", "text", "json", "TEXT", "JSON"} {
			err := validateLogging(LoggingOptions{Handler: handler})
			require.NoError(t, err, "handler: %s", handler)
		}
	})

	t.Run("invalid handler", func(t *testing.T) {
		err := validateLogging(LoggingOptions{Handler: "invalid"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported logging handler")
	})
}

func TestValidateUpstreams(t *testing.T) {
	t.Run("skip validation when not full mode", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{}
		err := validateUpstreams(options, ModeBasic)
		require.NoError(t, err)
	})

	t.Run("upstream ID cannot start with dollar", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["$invalid"] = UpstreamOptions{
			Targets: []TargetOptions{{Target: "localhost:8080"}},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot start with '$'")
	})

	t.Run("invalid balancer type", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Balancer: BalancerOptions{Type: "invalid_balancer"},
			Targets:  []TargetOptions{{Target: "localhost:8080"}},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported balancer")
	})

	t.Run("dns discovery without provider enabled", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Discovery: DiscoveryOptions{Type: "dns", Name: "example.com"},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "DNS provider is disabled")
	})

	t.Run("dns discovery without name", func(t *testing.T) {
		options := NewOptions()
		options.Providers.DNS.Enabled = true
		options.Upstreams["test"] = UpstreamOptions{
			Discovery: DiscoveryOptions{Type: "dns"},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "discovery name cannot be empty")
	})

	t.Run("nacos discovery without provider enabled", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Discovery: DiscoveryOptions{Type: "nacos", Name: "service"},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nacos service discovery provider is disabled")
	})

	t.Run("k8s discovery without provider enabled", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Discovery: DiscoveryOptions{Type: "k8s", Name: "service"},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "K8s service discovery provider is disabled")
	})

	t.Run("empty targets without discovery", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Targets: []TargetOptions{},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "targets cannot be empty")
	})

	t.Run("unsupported discovery type", func(t *testing.T) {
		options := NewOptions()
		options.Upstreams["test"] = UpstreamOptions{
			Discovery: DiscoveryOptions{Type: "unknown"},
		}
		err := validateUpstreams(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported discovery type")
	})

	t.Run("valid upstream with targets", func(t *testing.T) {
		options := NewOptions()
		options.SkipResolver = true
		options.Upstreams["test"] = UpstreamOptions{
			Targets: []TargetOptions{{Target: "localhost:8080"}},
		}
		err := validateUpstreams(options, ModeFull)
		require.NoError(t, err)
	})
}

func TestValidateUpstreams_ActiveHealthCheck(t *testing.T) {
	const (
		validInterval    = time.Second
		validTimeout     = 500 * time.Millisecond
		twoThreshold     = 2
		maxValidPort     = 65535
		invalidPort65536 = 65536
		invalidPortHi    = 70000
	)

	tests := []struct {
		name          string
		active        ActiveHealthOptions
		wantErr       bool
		wantStructure []string
		wantSubstr    string
	}{
		{
			name: "empty path disables validation",
			active: ActiveHealthOptions{
				Interval:         0,
				Timeout:          0,
				FailureThreshold: new(0),
				SuccessThreshold: new(0),
			},
			wantErr: false,
		},
		{
			name: "valid with omitted thresholds",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr: false,
		},
		{
			name: "valid with explicit thresholds",
			active: ActiveHealthOptions{
				Path:             "/readyz",
				Method:           "GET",
				Interval:         validInterval,
				Timeout:          validTimeout,
				FailureThreshold: new(twoThreshold),
				SuccessThreshold: new(twoThreshold),
			},
			wantErr: false,
		},
		{
			name: "zero interval",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Interval: 0,
				Timeout:  validTimeout,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "interval"},
			wantSubstr:    "interval",
		},
		{
			name: "zero timeout",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Interval: validInterval,
				Timeout:  0,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "timeout"},
			wantSubstr:    "timeout",
		},
		{
			name: "timeout equal to interval",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Interval: validInterval,
				Timeout:  validInterval,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "timeout"},
			wantSubstr:    "timeout",
		},
		{
			name: "timeout greater than interval",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Interval: validTimeout,
				Timeout:  validInterval,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "timeout"},
			wantSubstr:    "timeout",
		},
		{
			name: "zero failure threshold",
			active: ActiveHealthOptions{
				Path:             "/readyz",
				Interval:         validInterval,
				Timeout:          validTimeout,
				FailureThreshold: new(0),
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "failure_threshold"},
			wantSubstr:    "failure_threshold",
		},
		{
			name: "zero success threshold",
			active: ActiveHealthOptions{
				Path:             "/readyz",
				Interval:         validInterval,
				Timeout:          validTimeout,
				SuccessThreshold: new(0),
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "success_threshold"},
			wantSubstr:    "success_threshold",
		},
		{
			name: "path without leading slash",
			active: ActiveHealthOptions{
				Path:     "readyz",
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "path"},
			wantSubstr:    "path",
		},
		{
			name: "invalid method",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Method:   "FOO",
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "method"},
			wantSubstr:    "method",
		},
		{
			name: "negative port",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Port:     -1,
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "port"},
			wantSubstr:    "port",
		},
		{
			name: "port 65536",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Port:     invalidPort65536,
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "port"},
			wantSubstr:    "port",
		},
		{
			name: "port above 65535",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Port:     invalidPortHi,
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr:       true,
			wantStructure: []string{"upstreams", "api", "health_check", "active", "port"},
			wantSubstr:    "port",
		},
		{
			name: "valid port boundary 65535 and lowercase method",
			active: ActiveHealthOptions{
				Path:     "/readyz",
				Method:   "head",
				Port:     maxValidPort,
				Interval: validInterval,
				Timeout:  validTimeout,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := NewOptions()
			options.SkipResolver = true
			options.Upstreams["api"] = UpstreamOptions{
				Targets: []TargetOptions{{Target: "127.0.0.1:8080"}},
				HealthCheck: HealthCheckOptions{
					Active: tt.active,
				},
			}

			err := validateUpstreams(options, ModeFull)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantSubstr)
			var cfgErr InvalidConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, tt.wantStructure, cfgErr.Structure)
		})
	}
}

func TestValidateAccessLog(t *testing.T) {
	t.Run("valid access log", func(t *testing.T) {
		options := NewOptions()
		options.AccessLogs["main"] = AccessLogOptions{
			Template: "$http.request.method $http.request.path",
		}
		err := validateAccessLog(options.AccessLogs)
		require.NoError(t, err)
	})

	t.Run("invalid template variable", func(t *testing.T) {
		options := NewOptions()
		options.AccessLogs["main"] = AccessLogOptions{
			Template: "$invalid.variable",
		}
		err := validateAccessLog(options.AccessLogs)
		require.Error(t, err)
	})
}

func TestValidateServers(t *testing.T) {
	t.Run("server with empty bind", func(t *testing.T) {
		options := NewOptions()
		options.Servers["test"] = ServerOptions{
			Bind: "",
		}
		err := validateServers(options, ModeFull)
		require.Error(t, err)
	})

	t.Run("valid server", func(t *testing.T) {
		options := NewOptions()
		options.Servers["test"] = ServerOptions{
			Bind: ":8080",
		}
		err := validateServers(options, ModeFull)
		require.NoError(t, err)
	})
}

func TestValidateAI(t *testing.T) {
	t.Run("invalid provider missing handler", func(t *testing.T) {
		options := NewOptions()
		options.AI = &AIOptions{
			Providers: map[string]*AIProvider{
				"p1": {
					BaseURL: "http://localhost",
					APIKey:  "key",
				},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "handler is missing")
	})

	t.Run("invalid provider missing base_url", func(t *testing.T) {
		options := NewOptions()
		options.AI = &AIOptions{
			Providers: map[string]*AIProvider{
				"p1": {
					Handler: "openai-chat",
					APIKey:  "key",
				},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "base_url is missing")
	})

	t.Run("invalid model missing targets", func(t *testing.T) {
		options := NewOptions()
		options.Models = map[string]*AIModelOptions{
			"m1": {
				Balancer: &AIBalancerOptions{Type: "weighted"},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "targets cannot be empty")
	})

	t.Run("invalid model target format", func(t *testing.T) {
		options := NewOptions()
		options.Models = map[string]*AIModelOptions{
			"m1": {
				Targets: []AITargetOptions{
					{Target: "invalid_format", Weight: 1},
				},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid target format")
	})

	t.Run("invalid model target ai providers not configured", func(t *testing.T) {
		options := NewOptions()
		options.Models = map[string]*AIModelOptions{
			"m1": {
				Targets: []AITargetOptions{
					{Target: "p1/model", Weight: 1},
				},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "AI providers not configured")
	})

	t.Run("invalid model target unknown provider", func(t *testing.T) {
		options := NewOptions()
		options.AI = &AIOptions{
			Providers: map[string]*AIProvider{
				"p1": {
					Handler: "openai-chat",
					BaseURL: "http://localhost",
					APIKey:  "key",
				},
			},
		}
		options.Models = map[string]*AIModelOptions{
			"m1": {
				Targets: []AITargetOptions{
					{Target: "unknown_provider/model", Weight: 1},
				},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "specific provider 'unknown_provider' not found")
	})

	t.Run("valid AI config", func(t *testing.T) {
		options := NewOptions()
		options.AI = &AIOptions{
			Providers: map[string]*AIProvider{
				"p1": {
					Handler: "openai-chat",
					BaseURL: "http://localhost",
					APIKey:  "key",
				},
			},
		}
		options.Models = map[string]*AIModelOptions{
			"m1": {
				Targets: []AITargetOptions{
					{Target: "p1/model", Weight: 1},
				},
			},
		}
		err := ValidateConfig(options, ModeFull)
		require.NoError(t, err)
	})
}
