package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/resolver"
)

const (
	minConfigPath = "./../../test/config/min.yaml"
)

func TestConfigLoad(t *testing.T) {
	configPath := minConfigPath

	_, err := Load(configPath)
	require.NoError(t, err)

	t.Run("routes order", func(t *testing.T) {
		configPath := "./../../test/config/good.yaml"

		mainOptions, err := Load(configPath)
		require.NoError(t, err)

		assert.Equal(t, "all_routes1", mainOptions.Routes[1].ID)
		assert.Equal(t, "all_routes2", mainOptions.Routes[2].ID)
		assert.Equal(t, "all_routes3", mainOptions.Routes[3].ID)
	})
}

func TestConfigLoadExpandsEnvDirectives(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-openai-key")

	originalDNSResolver := dnsResolver
	dnsResolver = &resolver.Resolver{}
	t.Cleanup(func() {
		dnsResolver = originalDNSResolver
	})

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	content := `ai:
  providers:
    openai:
      handler: openai-chat
      base_url: https://api.openai.com/v1
      api_key: $env.OPENAI_API_KEY
`
	err := os.WriteFile(configPath, []byte(content), 0o600)
	require.NoError(t, err)

	mainOptions, err := Load(configPath)
	require.NoError(t, err)

	require.NotNil(t, mainOptions.AI)
	require.Contains(t, mainOptions.AI.Providers, "openai")
	assert.Equal(t, "test-openai-key", mainOptions.AI.Providers["openai"].APIKey)
}

func TestConfigFailCheck(t *testing.T) {
	configPath := "./../../test/config/wrong_access_log.yaml"
	_, err := Load(configPath)
	require.Error(t, err)

	configPath = "./../../test/config/duplicate_upstream.yaml"
	_, err = Load(configPath)
	require.Error(t, err)
}

func TestConfigAfterDynamicLoad(t *testing.T) {
	configPath := "./../../test/config/load_after_dynamic.yaml"
	_, err := Load(configPath)

	require.Error(t, err)
}

func TestDomainName(t *testing.T) {
	testDomains := []string{
		"example.com",
		"sub-domain.example.co.uk",
		"invalid.com",
		"valid123.com",
	}

	for _, domain := range testDomains {
		result := IsValidDomain(domain)
		assert.True(t, result)
	}

	testDomains = []string{
		"invalid-bb",
		"-invalid.com",
		"toolong" + "toolong" + "toolong" + "toolong" + "toolong" + "toolong", // Exceeds 253 characters
		"valid123_aa",
	}

	for _, domain := range testDomains {
		result := IsValidDomain(domain)
		assert.False(t, result, domain+" should be false")
	}
}

func TestDefaultPath(t *testing.T) {
	configPath := minConfigPath
	_, err := defaultPath(configPath)
	require.NoError(t, err)

	configPath = ""
	_, err = defaultPath(configPath)
	require.Error(t, err, "config file not found")
}

func TestDynamicProvider(t *testing.T) {
	watch := false

	mainOptions := Options{
		Providers: ProviderOptions{
			Nacos: NacosProviderOptions{
				Config: NacosConfigOptions{
					Enabled: true,
					Endpoints: []string{
						"http://10.1.1.1:8848",
					},
					Watch: &watch,
				},
			},
		},
	}

	providers, options, err := loadDynamic(mainOptions)
	require.NoError(t, err)
	assert.Equal(t, options, mainOptions)
	assert.Len(t, providers, 1)
}

func TestMergeOptions(t *testing.T) {
	t.Run("merge middlewares", func(t *testing.T) {
		mainOpts := NewOptions()
		content := `middlewares:
  rate_limit:
    type: rate_limit
`
		result, err := mergeOptions(mainOpts, content)
		require.NoError(t, err)
		assert.Contains(t, result.Middlewares, "rate_limit")
	})

	t.Run("duplicate middleware error", func(t *testing.T) {
		mainOpts := NewOptions()
		mainOpts.Middlewares["rate_limit"] = MiddlwareOptions{}
		content := `middlewares:
  rate_limit:
    type: rate_limit
`
		_, err := mergeOptions(mainOpts, content)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicated")
	})

	t.Run("merge servers", func(t *testing.T) {
		mainOpts := NewOptions()
		content := `servers:
  web:
    bind: ":8080"
`
		result, err := mergeOptions(mainOpts, content)
		require.NoError(t, err)
		assert.Contains(t, result.Servers, "web")
	})

	t.Run("duplicate server error", func(t *testing.T) {
		mainOpts := NewOptions()
		mainOpts.Servers["web"] = ServerOptions{}
		content := `servers:
  web:
    bind: ":8080"
`
		_, err := mergeOptions(mainOpts, content)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicated")
	})

	t.Run("merge services", func(t *testing.T) {
		mainOpts := NewOptions()
		content := `services:
  backend:
    url: http://localhost:8080
`
		result, err := mergeOptions(mainOpts, content)
		require.NoError(t, err)
		assert.Contains(t, result.Services, "backend")
	})

	t.Run("duplicate service error", func(t *testing.T) {
		mainOpts := NewOptions()
		mainOpts.Services["backend"] = ServiceOptions{}
		content := `services:
  backend:
    url: http://localhost:8080
`
		_, err := mergeOptions(mainOpts, content)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicated")
	})

	t.Run("merge upstreams", func(t *testing.T) {
		mainOpts := NewOptions()
		content := `upstreams:
  api:
    targets:
      - target: localhost:8080
`
		result, err := mergeOptions(mainOpts, content)
		require.NoError(t, err)
		assert.Contains(t, result.Upstreams, "api")
	})

	t.Run("duplicate upstream error", func(t *testing.T) {
		mainOpts := NewOptions()
		mainOpts.Upstreams["api"] = UpstreamOptions{}
		content := `upstreams:
  api:
    targets:
      - target: localhost:8080
`
		_, err := mergeOptions(mainOpts, content)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicated")
	})

	t.Run("invalid yaml error", func(t *testing.T) {
		mainOpts := NewOptions()
		content := `invalid: yaml: content: [`
		_, err := mergeOptions(mainOpts, content)
		require.Error(t, err)
	})

	t.Run("merge with nil maps", func(t *testing.T) {
		mainOpts := Options{}
		content := `middlewares:
  test:
    type: test
`
		result, err := mergeOptions(mainOpts, content)
		require.NoError(t, err)
		assert.NotNil(t, result.Middlewares)
	})

	t.Run("expand env directives", func(t *testing.T) {
		t.Setenv("BIND_ADDR", ":18080")

		mainOpts := NewOptions()
		content := `servers:
  web:
    bind: $env.BIND_ADDR
`
		result, err := mergeOptions(mainOpts, content)
		require.NoError(t, err)
		require.Contains(t, result.Servers, "web")
		assert.Equal(t, ":18080", result.Servers["web"].Bind)
	})
}

func TestWatch(t *testing.T) {
	t.Run("watch with nil providers", func(t *testing.T) {
		mainProvider = nil
		dynamicProviders = nil
		err := Watch()
		require.NoError(t, err)
	})
}

func TestAndSkipResolverFunc(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		configPath := minConfigPath
		path, err := TestAndSkipResolver(configPath)
		require.NoError(t, err)
		assert.Contains(t, path, "min.yaml")
	})

	t.Run("invalid config path", func(t *testing.T) {
		configPath := "./../../test/config/nonexistent.yaml"
		_, err := TestAndSkipResolver(configPath)
		require.Error(t, err)
	})

	t.Run("active health invalid config fails validation", func(t *testing.T) {
		tests := []struct {
			name        string
			activeBlock string
			wantField   string
		}{
			{
				name: "zero interval",
				activeBlock: `        path: /readyz
        interval: 0s
        timeout: 500ms`,
				wantField: "interval",
			},
			{
				name: "zero timeout",
				activeBlock: `        path: /readyz
        interval: 1s
        timeout: 0s`,
				wantField: "timeout",
			},
			{
				name: "timeout equal to interval",
				activeBlock: `        path: /readyz
        interval: 1s
        timeout: 1s`,
				wantField: "timeout",
			},
			{
				name: "zero failure threshold",
				activeBlock: `        path: /readyz
        interval: 1s
        timeout: 500ms
        failure_threshold: 0`,
				wantField: "failure_threshold",
			},
			{
				name: "invalid method",
				activeBlock: `        path: /readyz
        method: FOO
        interval: 1s
        timeout: 500ms`,
				wantField: "method",
			},
			{
				name: "negative port",
				activeBlock: `        path: /readyz
        port: -1
        interval: 1s
        timeout: 500ms`,
				wantField: "port",
			},
			{
				name: "port 65536",
				activeBlock: `        path: /readyz
        port: 65536
        interval: 1s
        timeout: 500ms`,
				wantField: "port",
			},
			{
				name: "port above 65535",
				activeBlock: `        path: /readyz
        port: 70000
        interval: 1s
        timeout: 500ms`,
				wantField: "port",
			},
			{
				name: "path without leading slash",
				activeBlock: `        path: readyz
        interval: 1s
        timeout: 500ms`,
				wantField: "path",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				dir := t.TempDir()
				configPath := filepath.Join(dir, "config.yaml")
				content := "upstreams:\n  api:\n    health_check:\n      active:\n" +
					tt.activeBlock +
					"\n    targets:\n      - target: \"127.0.0.1:8080\"\n"
				err := os.WriteFile(configPath, []byte(content), 0o600)
				require.NoError(t, err)

				_, err = TestAndSkipResolver(configPath)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantField)

				_, err = Load(configPath)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantField)
			})
		}
	})
}

func TestFindConfigurationLine(t *testing.T) {
	t.Run("json content", func(t *testing.T) {
		content := `{"logging": {"level": "debug"}}`
		path := []string{"logging", "level"}
		line := findConfigurationLine(content, path, "debug")
		assert.Equal(t, -1, line) // JSON doesn't have line concept like YAML
	})

	t.Run("yaml content", func(t *testing.T) {
		content := `logging:
  level: debug
  handler: text
`
		path := []string{"logging", "level"}
		line := findConfigurationLine(content, path, "debug")
		assert.GreaterOrEqual(t, line, 1)
	})

	t.Run("invalid content", func(t *testing.T) {
		content := `{{{invalid`
		path := []string{"key"}
		line := findConfigurationLine(content, path, "value")
		assert.Equal(t, -1, line)
	})
}
