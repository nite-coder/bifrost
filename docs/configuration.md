# Configuration File

This configuration file is divided into two primary types: `static configuration` and `dynamic configuration`.  The format should be `yaml`.

* `static configuration`: This configuration does not update dynamically. To apply any changes, the process must be restarted; only then will the configuration take effect. Examples include modifying server ports.
* `dynamic configuration`: This configuration takes effect immediately upon modification. Currently, only `routes`, `services`, `upstreams`, and `middlewares` fall under this category.

## Table of Contents

* [watch](#watch)
* [timer_resolution](#timer_resolution)
* [event_loops](#event_loops)
* [gopool](#gopool)
* [user_group](#user_group)
* [resolver](#resolver)
* [providers](#providers)
* [logging](#logging)
* [metrics](#metrics)
* [tracing](#tracing)
* [access_logs](#access_logs)
* [servers](#servers)
* [routes](#routes)
* [services](#services)
* [upstreams](#upstreams)
* [ai](#ai)
* [models](#models)
* [default](#default)

## watch

If `true`, the `watch` features of each provider will be enabled.  By default, `watch` is `true`.

The watch covers the provider paths, not the main configuration file. A change to the main file is picked up when a watched provider file is saved, or on a [hot reload](start_stop.md#zero-downtime-upgrade-hot-reload). A save that leaves the configuration as it was is logged as `bifrost config is unchanged, reload skipped`.

```yaml
watch: true
```

## timer_resolution

Sets the precision of the gateway's time cache settings. The default is 1 second, with a minimum setting of 1 millisecond (ms).

```yaml
timer_resolution: 1ms
```

## event_loops

This represents the number of epoll created by bifrost, which has been automatically adjusted according to the number of P (runtime.GOMAXPROCS(0)) by default, and users generally don't need to care.

```yaml
event_loops: 4
```

## gopool

If `true`, the goroutine pool is used.  Default is `false`

```yaml
gopool: true
```

## user_group

The gateway process runs as a background task (daemon) under a specified user and group.

```yaml
user: nobody
group: nogroup
```

## resolver

The list of dns servers.  By default, Bifrost will resolve all domain name and cache all IPs when the gateway starts.  The cache will not refresh until the gateway is restarted or reloaded.

Example:

```yaml
resolver:
  servers: ["8.8.8.8:53"]
  timeout: 3s
  hosts_file: "/etc/hosts"
  order: ["last", "a", "cname"]
```

| Field      | Type       | Default                  | Description                                                            |
| ---------- | ---------- | ------------------------ | ---------------------------------------------------------------------- |
| servers    | `[]string` |                          | List of dns servers.  Default load dns servers from `/etc/resolv.conf` |
| timeout    | `string`   | `0s`                     | Query timeout for dns server                                           |
| hosts_file | `string`   | `/etc/hosts`             | Path of hosts file                                                     |
| order      | `[]string` | `["last", "a", "cname"]` | Order of dns resolution                                                |

## providers

Please refer to [providers.md](providers.md)

## logging

Error logging configuration.

Example:

```yaml
logging:
  handler: text
  level: info
  output: stderr
```

| Field                      | Type     | Default | Description                                                                      |
| -------------------------- | -------- | ------- | -------------------------------------------------------------------------------- |
| handler                    | `string` | `text`  | Log format; supports `text` and `json`                                           |
| level                      | `string` | `info`  | Log level; options are  `debug`, `info`, `warn`, `error`. Not enabled by default |
| output                     | `string` |         | Log output location; supports `stdout`, `stderr`, or file path                   |
| disable_redirect_stdstream | `bool`   | `false` | Disable redirection of os.stdout and os.stderr to the log file                   |

## metrics

Monitoring indicators; supports both `prometheus` (pull mode) and `otlp` (push mode). Both modes can be enabled simultaneously.

Example:

```yaml
metrics:
  # Pull mode - Prometheus format endpoint
  prometheus:
    enabled: true
    server_id: "apiv1"
    path: "/metrics"
    latency_buckets: [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10]
    ai_tps_buckets: [1, 10, 20, 30, 40, 50, 60, 80, 100, 150, 200]
  
  # Push mode - OTLP exporter
  otlp:
    enabled: false
    service_name: "bifrost"
    endpoint: "otel-collector:4317"
    flush: 15s
    timeout: 10s
    insecure: false
```

### Prometheus (Pull Mode)

| Field                      | Type        | Default                                                                       | Description                                        |
| -------------------------- | ----------- | ----------------------------------------------------------------------------- | -------------------------------------------------- |
| prometheus.enabled         | `bool`      | `false`                                                                       | Enables prometheus support                         |
| prometheus.server_id       | `string`    |                                                                               | Server  used to expose metrics                     |
| prometheus.path            | `string`    | `/metrics`                                                                    | set the metric path                                |
| prometheus.latency_buckets | `[]float64` | `0.005`, `0.01`, `0.025`, `0.05`, `0.1`, `0.25`, `0.5`, `1`, `2.5`, `5`, `10` | Latency bucket levels for time-based metrics (sec) |
| prometheus.ai_tps_buckets  | `[]float64` | `1`, `10`, `20`, `30`, `40`, `50`, `60`, `80`, `100`, `150`, `200`            | Bucket levels for AI TPS metrics (tokens/sec)      |

### OTLP (Push Mode)

| Field             | Type            | Default | Description                                                    |
| ----------------- | --------------- | ------- | -------------------------------------------------------------- |
| otlp.enabled      | `bool`          | `false` | Enables OTLP metrics export                                    |
| otlp.service_name | `string`        |         | OpenTelemetry resource service.name attribute                  |
| otlp.endpoint     | `string`        |         | OTLP collector endpoint (e.g., `otel-collector:4317`)          |
| otlp.flush        | `time.Duration` | `15s`   | Push interval for metrics export                               |
| otlp.timeout      | `time.Duration` | `10s`   | Timeout for export operations                                  |
| otlp.insecure     | `bool`          | `false` | If true, uses insecure connection (no TLS)                     |

## tracing

Supports `opentelemetry` for tracing, passing logs to an otel collector server. To enable tracing features, configure it with the tracing middleware.
Bifrost follows [official OpenTelemetry semantic conventions v1.39.0](https://github.com/open-telemetry/semantic-conventions/blob/v1.39.0/docs/http/http-spans.md)

Example:

```yaml
tracing:
  enabled: false
  service_name: "bifrost"
  propagators: ["tracecontext", "baggage"]
  endpoint: otel-collector:4317
  insecure: true
  sampling_rate: 1.0
  batch_size: 500
  flush: 2s
  queue_size: 50000
```

| Field         | Type            | Default                   | Description                                                                                                                                                         |
| :------------ | :-------------- | :------------------------ | :------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| enabled       | `bool`          | `false`                   | Enables opentelemetry tracing support                                                                                                                               |
| service_name  | `string`        | `bifrsot`                 | The service name of the gateway                                                                                                                                     |
| propagators   | `[]string`      | `tracecontext`, `baggage` | The supported propagators are: `tracecontext`, `baggage`, `b3`, `jaeger`                                                                                            |
| endpoint      | `string`        | `localhost:4317`          | The address and port of the otel collector. If the endpoint starts with `http` or `https`, it will use the HTTP protocol. Otherwise, it will use the gRPC protocol. |
| insecure      | `bool`          | `false`                   | Certificate verification                                                                                                                                            |
| sampling_rate | `float64`       | `1.0`                     | A given fraction of traces. Fractions >= 1 will always sample. Fractions < 0 are treated as zero.                                                                   |
| batch_size    | `int64`         | `100`                     | Maximum number of spans to be sent in a single batch export                                                                                                         |
| flush         | `time.Duration` | `5s`                      | Maximum time to wait before sending a batch of spans, regardless of batch size                                                                                      |
| queue_size    | `int64`         | `10000`                   | Maximum number of spans that can be queued before being dropped                                                                                                     |
| timeout       | `time.Duration` | `10s`                     | Maximum duration allowed for the entire trace export operation, including connection establishment and data transmission                                            |

## middlewares

Supports custom middleware development with Golang for external middleware. Details are available in the [middlewares](./middlewares.md)

Example:

```yaml
middlewares:
  timing:  # Middleware name, must be unique
    type: timing_logger
```

| Field  | Type     | Default | Description           |
| ------ | -------- | ------- | --------------------- |
| type   | `string` |         | Middleware type       |
| params | `any`    |         | Middleware parameters |

## access_logs

Record the access log; you can use the directives lists in the [directives](./directive.md)

Example:

```yaml
access_logs:
  my_access_log: # Unique request log name for reuse
    output: stderr
    buffering_size: 65536
    time_format: "2006-01-02T15:04:05"
    escape: json
    flush: 1m
    template: >
      {"time":"$time",
      "remote_addr":"$network.peer.address",
      "host":"$http.request.host",
      "request":"$http.request",
      "req_body":"$http.request.body",
      "x_forwarded_for":"$http.request.header.x-forwarded-for",
      "upstream_addr":"$upstream.request.host",
      "upstream_request":"$upstream.request",
      "upstream_duration":"$upstream.duration",
      "upstream_status":"$upstream.response.status_code",
      "status":"$http.response.status_code",
      "duration":"$http.request.duration"}
```

| Field          | Type            | Default               | Description                                                                                                |
| -------------- | --------------- | --------------------- | ---------------------------------------------------------------------------------------------------------- |
| output         | `string`        |                       | Output location; supports `stderr` or file path. If empty, no log will be printed                          |
| buffering_size | `int`           | `65536`               | Output buffer size, in bytes                                                                               |
| time_format    | `string`        | `2006-01-02 15:04:05` | Time format; use [golang time format](https://yourbasic.org/golang/format-parse-string-time-date-example/) |
| escape         | `string`        | `none`                | Escape characters; options are `none`, `json`, `default`                                                   |
| template       | `string`        |                       | Request log format                                                                                         |
| flush          | `time.Duration` | `0`                   | Time interval for writing logs to disk; `0`: allow the OS to flush logs to disk.                           |

## servers

Server configuration, supporting `middlewares` for port control and other settings. Server names must be unique.

```yaml
servers:
  my-wallet:  # Unique server name
    bind: ":8001"
    reuse_port: false
    tcp_fast_open: false
    tcp_quick_ack: false
    http2: false
    logging:
      level: info
      handler: text
      output: "./logs/extenal.log"
    timeout:
      keepalive: 60s
      read: 60s
      write: 60s
      graceful: 10s
    observability:
      tracing:
        enabled: true
        attributes:
          network.local.address: "$hostname"
    access_log_id: my_access_log
    middlewares:
      - type: xxx
```

| Field                            | Type                | Default                       | Description                                                                                  |
| -------------------------------- | ------------------- | ----------------------------- | -------------------------------------------------------------------------------------------- |
| bind                             | `string`            |                               | Port binding                                                                                 |
| reuse_port                       | `bool`              | `false`                       | Enables reuse port; Linux only                                                               |
| tcp_fast_open                    | `bool`              | `false`                       | Enables TCP fast open; Linux only                                                            |
| tcp_quick_ack                    | `bool`              | `false`                       | Enables TCP quick ack; Linux only                                                            |
| backlog                          | `int`               |                               | Limits TCP backlog count; Linux only                                                         |
| http2                            | `bool`              | `false`                       | Enables HTTP2                                                                                |
| proxy_protocol                   | `bool`              | `false`                       | Enables proxy protocol (support v1/v2)                                                       |
| logging.handler                  | `string`            | `text`                        | Log format; supports `text`, `json`                                                          |
| logging.level                    | `string`            | `info`                        | Log level; options are `debug`, `info`, `warn`, `error`. Not enabled by default              |
| logging.output                   | `string`            |                               | Output location; supports `stderr` or file path. If empty, no log will be printed            |
| timeout.keepalive                | `time.Duration`     | `60s`                         | Keepalive timeout                                                                            |
| timeout.read                     | `time.Duration`     | `60s`                         | Read timeout                                                                                 |
| timeout.write                    | `time.Duration`     | `60s`                         | Write timeout                                                                                |
| timeout.graceful                 | `time.Duration`     | `10s`                         | Graceful shutdown timeout                                                                    |
| max_request_body_size            | `int`               | `4MB`                         | Max body size of a request.  Unit: byte                                                      |
| read_buffer_size                 | `int`               | `4MB`                         | Set the read buffer size while limiting the HTTP header size.  Unit: byte                    |
| pprof                            | `bool`              | `false`                       | pprof lets you collect CPU profiles, traces, and heap profiles for your Go programs via HTTP |
| access_log_id                    | `string`            |                               | Specifies the access log to use                                                              |
| trusted_cidrs                    | `[]string`          | `0.0.0.0/0`,`::/0`            | Proxies whose client address headers are believed. See [client IP](#client-ip)               |
| remote_ip_headers                | `[]string`          | `X-Forwarded-For`,`X-Real-IP` | Client address headers, searched in order. See [client IP](#client-ip)                       |
| observability.tracing.enabled    | `bool`              | `true`                        | Enable or disable the tracing feature                                                        |
| observability.tracing.attributes | `map[string]string` | `true`                        | The attributes of the span                                                                   |
| middlewares                      | `[]Middleware`      |                               | middleware of the server. Details are available in the [middlewares](./middlewares.md)       |

### client IP

The client IP is used by access logs, the `$client_ip` variable and middlewares such as `ip_restriction`. When `trusted_cidrs` or `remote_ip_headers` is set, bifrost finds it like this:

1. If the direct peer is not inside `trusted_cidrs`, the client IP is the address of the peer and no header is read. A unix socket peer is treated as `127.0.0.1` for this check.
2. Otherwise the headers in `remote_ip_headers` are searched in order. All lines with the same header name are joined, in the order they arrived, into one comma separated list. The list is read from right to left and the first address outside `trusted_cidrs` is the client IP. If every address is inside `trusted_cidrs`, the leftmost one is used.
3. An entry that is not an IP address ends the search of that header and the next header is searched. If no header gives an address, the client IP is the address of the peer.

An address taken from a header is returned in its canonical form, for example `::ffff:203.0.113.9` becomes `203.0.113.9`.

Behind a load balancer, set `trusted_cidrs` to the address ranges of the load balancer and of every other proxy in front of bifrost, and set `remote_ip_headers` to the header that the load balancer writes:

```yaml
servers:
  web:
    bind: ":8001"
    trusted_cidrs: ["10.0.0.0/24"]
    remote_ip_headers: ["X-Forwarded-For"]
```

The ranges above are an example, use the ones your load balancer connects from. If the load balancer also appends its own public address to `X-Forwarded-For`, add that address too, otherwise it is taken as the client IP.

* Do not leave `trusted_cidrs` at its default on a server that clients can reach. The default trusts every peer and every address, so the client can choose its own client IP.
* Do not list a header that your proxies do not write or remove, because the client can send it. `X-Real-IP` is in the default list.
* A bifrost behind another proxy, including another bifrost, that uses the client IP for access control or rate limiting must set `remote_ip_headers: ["X-Forwarded-For"]`. With the default list, `X-Real-IP` is read whenever `X-Forwarded-For` gives no address, and the client can send it through the outer proxy.
* If neither setting is present, only the first line of each header is read and every peer is trusted. Do not use the client IP for access control in that case.

The upstream receives one `X-Forwarded-For` line: all lines of the request joined in the order they arrived, followed by the address of the peer. A single empty header is forwarded as it is.

With `http2: true` the client IP follows the rules above, but the address of the connection is not available to the rest of bifrost: `$network.peer.address` and the peer address added to `X-Forwarded-For` for the upstream are `0.0.0.0`. The `coraza` middleware (WAF) also sees `0.0.0.0` as the address of the connection, so its rules on `REMOTE_ADDR` do not work there. An upstream must not rely on the last address of that header from such a server. If neither setting is present, the client IP of a request without these headers is `0.0.0.0` as well.

## routes

Routing configuration, controlling request path forwarding rules to a specified `service`. Supports middlewares. Route names must be unique. Details in the [Routing Guide](./routes.md)

```yaml
routes:
  spot-orders: # Unique route name
    methods: []
    paths:
      - /api/v1/orders
    route: /api/v1/orders/{order_id}
    servers: ["extenal", "extenal_tls"]
    tags: ["order"]
    service_id: api-service
    middlewares:
      - type: xxx
```

| Field       | Type           | Default | Description                                                                            |
| ----------- | -------------- | ------- | -------------------------------------------------------------------------------------- |
| methods     | `[]string`     |         | HTTP methods; if empty, all http methods are supported                                 |
| paths       | `[]string`     |         | http path                                                                              |
| route       | `string`       |         | The path template is in the format used for displaying metric paths                    |
| servers     | `[]string`     |         | Servers to apply the route; all servers if empty                                       |
| tags        | `[]string`     |         | List of tags                                                                           |
| service_id  | `string`       |         | Service ID                                                                             |
| middlewares | `[]Middleware` |         | middleware of the routes. Details are available in the [middlewares](./middlewares.md) |

## services

Defines business services, managing configuration, protocol details, and other settings. Services can share the same `upstream`. Service names must be unique.

```yaml
services:
  api-service: # Unique service name
    timeout:
      read: 3s
      write: 3s
      idle: 600s
      dail: 3s
    max_conns_per_host: 1
    tls_verify: false
    protocol: http
    url: http://test-server:8000
```

| Field              | Type            | Default | Description                                                                             |
| ------------------ | --------------- | ------- | --------------------------------------------------------------------------------------- |
| timeout.read       | `time.Duration` | `60s`   | Read timeout                                                                            |
| timeout.write      | `time.Duration` | `60s`   | Write timeout                                                                           |
| timeout.idle       | `time.Duration` | `60s`   | Idle timeout                                                                            |
| timeout.dail       | `time.Duration` | `60s`   | Dial timeout                                                                            |
| timeout.grpc       | `time.Duration` | `0`     | `grpc` request timeout                                                                  |
| max_conns_per_host | `int64`         | `1024`  | Maximum connections per host                                                            |
| tls_verify         | `bool`          | `false` | Validates server certificate                                                            |
| pass_host_header   | `bool`          | `true`  | Allows to forward client Host header to upstream target                                 |
| protocol           | `string`        | `http`  | Protocol for upstream, `http`, `http2`, `grpc` are supported                            |
| url                | `string`        |         | Upstream URL                                                                            |
| middlewares        | `string`        |         | middleware of the service. Details are available in the [middlewares](./middlewares.md) |

## upstreams

The upstream configuration defines load balancing rules for backend servers. The upstream name must be unique.

```yaml
upstreams:
  test-server: # Unique upstream name
    balancer:
      type: "round_robin"
      # params:
      #   "hash_on": "$var.user_id"  # required for `chash` balancer
    health_check:
      passive:
        max_fails: 1
        fail_timeout: 10s
      # active:
      #   path: "/readyz"
      #   method: "GET"
      #   interval: 1s
      #   timeout: 500ms
      #   port: 0
      #   success_threshold: 2
      #   failure_threshold: 2
    targets:
      - target: "127.0.0.1:8000"
        weight: 1
```

| Field                                  | Type                | Default       | Description                                                                              |
| -------------------------------------- | ------------------- | ------------- | ---------------------------------------------------------------------------------------- |
| balancer.type                          | `string`            | `round_robin` | Load balancing algorithm; supports `round_robin`、`random`、`weighted`、`chash`          |
| balancer.params                        | `map[string]string` |               | `hash_on` variable used for hash-based load balancing, effective only if type is `chash` |
| discovery.type                         | `string`            |               | discovery type.  Please refer to [Provider](./providers.md)                              |
| discovery.name                         | `string`            |               | discovery name                                                                           |
| discovery.namespace                    | `string`            |               | discovery namespace                                                                      |
| health_check.passive.fail_timeout      | `time.Duration`     | `0`           | Time window for tracking failure counts                                                  |
| health_check.passive.max_fails         | `int32`             | `0`           | Maximum failure count; `0` - indicates no limit                                          |
| health_check.active.path               | `string`            |               | HTTP request path for active health checks (must start with `/`); non-empty enables it   |
| health_check.active.method             | `string`            | `GET`         | HTTP method used for active health check probes (`GET`, `POST`, `PUT`, `DELETE`, `PATCH`, `HEAD`, `OPTIONS`, `TRACE`, `CONNECT`, case-insensitive) |
| health_check.active.interval           | `time.Duration`     |               | Probe interval; required and must be `> 0` when `active.path` is non-empty               |
| health_check.active.timeout            | `time.Duration`     |               | Per-probe timeout; required and must satisfy `0 < timeout < interval` when enabled       |
| health_check.active.port               | `int`               | `0`           | Override probe port (`0`–`65535`); `0` uses each endpoint's own port                     |
| health_check.active.success_threshold  | `int`               | `1`           | Consecutive 2xx probes required to mark an unhealthy endpoint healthy (`>= 1` if set)    |
| health_check.active.failure_threshold  | `int`               | `1`           | Consecutive failed probes required to mark a healthy endpoint unhealthy (`>= 1` if set)  |
| targets.target                         | `string`            |               | Target address                                                                           |
| targets.weight                         | `int32`             | `1`           | Weight for load balancing                                                                |
| targets.tags                           | `map[string]string` |               | target's tags                                                                            |

Active health check behavior:
- **Initial synchronous round**: When an upstream with `health_check.active.path` is created, Bifrost probes all endpoints in parallel once before returning; each endpoint's initial active health state is set directly from that first probe result regardless of `failure_threshold` or `success_threshold`.
- **Fail open**: When all endpoints of an upstream are active-unhealthy, Bifrost enters fail-open mode (logs a `Warn` once and allows routing to all endpoints, still honoring passive health check rules if enabled) until at least one endpoint recovers (logs a `Notice` once).
- **Protocol**: Active health checks always probe endpoints over `http://` even if the service proxies to an `https` backend.

## ai

The `ai` section configures global settings for the AI Gateway, such as LLM providers and pricing defaults.

Example:

```yaml
ai:
  # Path to an external JSON file for model pricing. 
  # If not specified, Bifrost uses embedded default prices.
  pricing_file: "/etc/bifrost/custom_prices.json"

  providers:
    openai-official:
      handler: "openai-chat"
      base_url: "https://api.openai.com/v1"
      api_key: "$env.OPENAI_API_KEY"
```

| Field        | Type                      | Default | Description                                                                                                   |
| ------------ | ------------------------- | ------- | ------------------------------------------------------------------------------------------------------------- |
| pricing_file | `string`                  |         | Path to a custom JSON file containing model rates (USD per 1M tokens).                                        |
| providers    | `map[string]*AIProvider`  |         | Definition of upstream LLM providers.                                                                         |

## models

The `models` section is specifically designed for AI Gateway mode. It maps a virtual model requested by the client (e.g., `gpt-4o`) to one or more physical target models (e.g., `openai/gpt-4o` or `azure/gpt-4o-deployment`). 

When multiple targets are defined, Bifrost uses the specified `balancer` to distribute requests among them.

Example:

```yaml
models:
  gpt-4o: # Virtual model name requested by the client
    balancer:
      type: "weighted"
    targets:
      - target: "openai/gpt-4o"
        weight: 70
        pricing:
          input_per_mtok: 2.50       # $2.50 per 1M prompt tokens
          output_per_mtok: 10.00     # $10.00 per 1M completion tokens
          cached_input_per_mtok: 1.25 # $1.25 per 1M cached prompt tokens
      - target: "azure/gpt-4o-westus"
        weight: 30
  
  claude-3-5-sonnet:
    balancer:
      type: "round_robin"
    targets:
      - target: "anthropic/claude-3-5-sonnet-20240620"
        weight: 1
      - target: "bedrock/anthropic.claude-3-5-sonnet-20240620-v1:0"
        weight: 1
```

| Field           | Type              | Default       | Description                                                                                                   |
| --------------- | ----------------- | ------------- | ------------------------------------------------------------------------------------------------------------- |
| balancer.type   | `string`          | `weighted`    | Load balancing algorithm to select a target. Supports `round_robin`, `random`, `weighted`, `chash`.           |
| targets.target  | `string`          |               | The actual physical model identifier in the format `provider/model_id` (e.g., `openai/gpt-4-turbo`).          |
| targets.weight  | `int32`           | `1`           | The weight of the target for load balancing. Higher weight means more traffic.                                |
| targets.pricing | `Pricing`         |               | (Optional) Pricing override for this specific target. Rates are in USD per 1 million tokens.                  |

### Model Pricing Resolution

Bifrost calculates AI costs using a multi-level fallback mechanism:
1. **Target Override**: Uses the `pricing` defined within a specific target in the `models` section.
2. **External Global**: Uses the rates defined in the file specified by `ai.pricing_file`.
3. **Embedded Global**: Uses Bifrost's built-in model price list (`prices.json`).


## default

The default option allow you to set default value for `service`, `upstream` object.

```yaml
default:
  service:
    timeout:
      read: 3s
      write: 3s
      idle: 600s
      dail: 3s
  upstream:
    max_fails: 1
    fail_timeout: 10s
```

| Field                 | Type            | Default | Description                                                  |
| --------------------- | --------------- | ------- | ------------------------------------------------------------ |
| service.protocol      | `string`        |         | Protocol for upstream, `http`, `http2`, `grpc` are supported |
| service.timeout.read  | `time.Duration` |         | Read timeout                                                 |
| service.timeout.write | `time.Duration` |         | Write timeout                                                |
| service.timeout.idle  | `time.Duration` |         | Idle timeout                                                 |
| service.timeout.dail  | `time.Duration` |         | Dial timeout                                                 |
| service.timeout.grpc  | `time.Duration` |         | `grpc` request timeout                                       |
| upstream.max_fails    | `int32`         |         | Maximum failure count; `0` - indicates no limit              |
| upstream.fail_timeout | `int32`         |         | Time window for tracking failure counts                      |
