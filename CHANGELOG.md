# CHANGELOG

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## unrelease


## [0.12.0] (2026-12-31)

## Added

- Add active health checks for upstream endpoints, with fail open when every endpoint is unhealthy and validation of the check's `path`, `method` and `port` ([#150](https://github.com/nite-coder/bifrost/pull/150) by [0x5487](https://github.com/0x5487))
- Add Brotli to the `compression` middleware, chosen by the `q` values of `Accept-Encoding`, with the new param `min_length` ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- Add one `level` for every encoding of the `compression` middleware: gzip uses `level` and Brotli uses `level - 2`, not below 0 ([#157](https://github.com/nite-coder/bifrost/pull/157) by [0x5487](https://github.com/0x5487))

## Fixed

- Fix `trusted_cidrs` and `remote_ip_headers` reading only the first line of each header, which let a client choose its IP behind a proxy that adds its own `X-Forwarded-For` line; all lines are now read from right to left ([#163](https://github.com/nite-coder/bifrost/pull/163) by [0x5487](https://github.com/0x5487))
- Fix `trusted_cidrs` and `remote_ip_headers` being ignored on servers with `http2: true` ([#163](https://github.com/nite-coder/bifrost/pull/163) by [0x5487](https://github.com/0x5487))
- Fix the upstream receiving only the first `X-Forwarded-For` line, or none of them when a `Connection` header names it; the lines are now joined into one, followed by the peer address ([#163](https://github.com/nite-coder/bifrost/pull/163) by [0x5487](https://github.com/0x5487))
- Fix `compression` middleware overwriting `Vary`, compressing for clients that refuse an encoding with `q=0`, and changing `HEAD`, `204`, `206`, `304`, `no-transform`, tiny, binary and `text/event-stream` responses ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- Fix `compression` middleware reading a stream of unknown length into memory and holding it back until its end; bodies above 8 MiB are no longer compressed ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- Fix `compression` middleware answering with an empty complete body when the upstream connection breaks in the middle of a body ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- Fix `compression` middleware not matching `excluded_paths` when the request has a query ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- Fix hot reload stopping the only working worker when the new worker exits or is not ready in time; the old worker keeps serving and the error is logged ([#155](https://github.com/nite-coder/bifrost/pull/155) by [0x5487](https://github.com/0x5487))
- Fix a change of routes alone not being applied by the file watcher although the log reported a successful reload; a save that changes nothing is now logged as skipped ([#155](https://github.com/nite-coder/bifrost/pull/155) by [0x5487](https://github.com/0x5487))
- Fix the master staying up without a worker after a worker restart that could not be started, and serve signals while it waits to restart ([#155](https://github.com/nite-coder/bifrost/pull/155) by [0x5487](https://github.com/0x5487))
- Fix infra tests starting the whole test binary again on `SIGHUP` ([#155](https://github.com/nite-coder/bifrost/pull/155) by [0x5487](https://github.com/0x5487))
- Fix `addprefix` middleware mutating spare capacity of its configured prefix slice across concurrent requests by rendering into a pooled buffer before calling `SetPathBytes` ([#154](https://github.com/nite-coder/bifrost/pull/154) by [0x5487](https://github.com/0x5487))
- Fix HTTP/2 proxy sending bytes from another request when the upstream answers early with headers and an empty body by cloning the buffered request body in `hzadaptor.ToHTTPRequest` ([#153](https://github.com/nite-coder/bifrost/pull/153) by [0x5487](https://github.com/0x5487))
- Fix `OpenAIChatAdapter.StreamChat` returning a reader over a pooled response buffer on non-streaming responses by cloning `resp.Body()` before `Reset` ([#153](https://github.com/nite-coder/bifrost/pull/153) by [0x5487](https://github.com/0x5487))
- Fix gRPC proxy racing with `loopyWriter` after `Invoke` returns early by cloning the request payload in `rawCodec.Marshal` ([#153](https://github.com/nite-coder/bifrost/pull/153) by [0x5487](https://github.com/0x5487))
- Fix HTTP proxy upgrade returning 200 OK without logging when the backend responds 101 with a non-printable `Upgrade` header, log each upgrade error once in `ServeHTTP`, and close `backendConn` on every error before handing it to `handleUpgradeResponse` ([#153](https://github.com/nite-coder/bifrost/pull/153) by [0x5487](https://github.com/0x5487))
- Fix HTTP proxy sending a request upstream with the path and query of a concurrent request; the exported `JoinURLPath` now returns a `string` instead of `[]byte` ([#152](https://github.com/nite-coder/bifrost/pull/152) by [0x5487](https://github.com/0x5487))
- Fix trace span attributes and the `$http.request.body.json.*` / `$http.response.body.json.*` variables changing after the request's buffers are reused ([#152](https://github.com/nite-coder/bifrost/pull/152) by [0x5487](https://github.com/0x5487))
- Fix CORS middleware to apply response headers after upstream proxying and preserve existing `Vary` header values ([#147](https://github.com/nite-coder/bifrost/pull/147) by [0x5487](https://github.com/0x5487))
- Fix rate limit middleware to round `header_reset` up to the next whole second, align local limiter expiration using a single real clock, and preserve millisecond precision in Redis `TIME` calculations ([#148](https://github.com/nite-coder/bifrost/pull/148) by [0x5487](https://github.com/0x5487))
- Fix in-process reload leaking the active health checkers of the replaced upstream manager ([#150](https://github.com/nite-coder/bifrost/pull/150) by [0x5487](https://github.com/0x5487))
- Fix weighted balancer picking an endpoint that turned unavailable during `Select` ([#150](https://github.com/nite-coder/bifrost/pull/150) by [0x5487](https://github.com/0x5487))
- Fix flaky `TestTracer`, `TestReverseProxyQuery` and `TestBifrost` ([#150](https://github.com/nite-coder/bifrost/pull/150) by [0x5487](https://github.com/0x5487))

## Changed

- **Breaking:** `compression.NewMiddleware` returns an error, and a `level` outside 1 to 9 is rejected when the configuration is loaded ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- `compression` middleware compresses only text, JSON, JavaScript, XML and SVG bodies of at least `min_length` bytes, 1024 by default ([#156](https://github.com/nite-coder/bifrost/pull/156) by [0x5487](https://github.com/0x5487))
- Reduce request-path allocations by pre-parsing directive templates once (`variable.Template`), adding `variable.AppendString`, rendering `accesslog`, `ratelimit`, `setvars`, `addprefix`, and `replacepath` into `bytebufferpool` buffers (with `BufferedLogger.WriteBytes`), reading metrics labels once via `GetMetricWithLabelValues` without map allocations, and packing `RequestOriginal` bytes into one backing slice ([#154](https://github.com/nite-coder/bifrost/pull/154) by [0x5487](https://github.com/0x5487))
- **Breaking:** replace `gopkg.in/yaml.v3` with `go.yaml.in/yaml/v4`; `config.Options.RoutesMap` and `UnmarshalYAML` take a v4 node, so importers decoding bifrost config types must use `go.yaml.in/yaml/v4`, and YAML error messages follow v4's wording ([#151](https://github.com/nite-coder/bifrost/pull/151) by [0x5487](https://github.com/0x5487))
- Bump all packages and drop Go v1.25 support ([#146](https://github.com/nite-coder/bifrost/pull/146) by [0x5487](https://github.com/0x5487))



## [0.11.0] (2026-07-05)

### Added

- Introduced an experimental AI Gateway, currently supporting OpenAI-compatible completion and chat completion modes for streamlined LLM integrations. ([#130](https://github.com/nite-coder/bifrost/pull/130) by [0x5487](https://github.com/0x5487))

## Security

- Bump OpenTelemetry package to `v1.43.0` ([#131](https://github.com/nite-coder/bifrost/pull/131) by [0x5487](https://github.com/0x5487))

## Changed

- Expand `$env.` directives during config loading so secret values can be injected from environment variables without manual parsing at each usage site. ([#132](https://github.com/nite-coder/bifrost/pull/132) by [0x5487](https://github.com/0x5487))
- Refactor middleware registration to use strongly typed configuration structs with `mapstructure` integration, replacing the legacy generic registration approach. ([#133](https://github.com/nite-coder/bifrost/pull/133) by [0x5487](https://github.com/0x5487))
- Refactor Service and Upstream architecture to centralize target health states globally via a shared UpstreamManager, while instantiating load balancers and proxy client connections dynamically at the Service level. ([#133](https://github.com/nite-coder/bifrost/pull/133) by [0x5487](https://github.com/0x5487))
- Refactor the internal architecture to allow `Upstream` instances to be shared globally across multiple `Service` instances. ([#134](https://github.com/nite-coder/bifrost/pull/134) by [0x5487](https://github.com/0x5487))
- Refactor the internal architecture to allow `Upstream` instances to be shared globally across multiple `Service` instances. ([#134](https://github.com/nite-coder/bifrost/pull/134) by [0x5487](https://github.com/0x5487))
- Bump k8s to v0.35.6 ([#135](https://github.com/nite-coder/bifrost/pull/135) by [0x5487](https://github.com/0x5487))
- Bump go-proxyproto to v0.12.0 ([#135](https://github.com/nite-coder/bifrost/pull/135) by [0x5487](https://github.com/0x5487))
- Bump coraza to v3.7.0 ([#135](https://github.com/nite-coder/bifrost/pull/135) by [0x5487](https://github.com/0x5487))

## [0.10.0] (2026-04-13)

## Fixed

- Ensure CLI console output for config testing is always visible by using standard library log instead of slog ([#113](https://github.com/nite-coder/bifrost/pull/113) by [0x5487](https://github.com/0x5487))
- Fix missing access log and metrics tracers for HTTP/2 requests in standard library bridge ([#116](https://github.com/nite-coder/bifrost/pull/116) by [0x5487](https://github.com/0x5487))
- Fix gRPC proxy to preserve response trailers and set content type correctly ([#117](https://github.com/nite-coder/bifrost/pull/117) by [0x5487](https://github.com/0x5487))
- rename `LoggingOtions` to `LoggingOptions` ([#121](https://github.com/nite-coder/bifrost/pull/121) by [0x5487](https://github.com/0x5487))
- Resolve various linting warnings (gosec, nilnil, bodyclose, etc.) and follow security best practices ([#122](https://github.com/nite-coder/bifrost/pull/122), [#124](https://github.com/nite-coder/bifrost/pull/124) by [0x5487](https://github.com/0x5487))

## Security

- Bump OpenTelemetry package to `v1.40.0` and update semantic conventions to v1.39.0 ([#112](https://github.com/nite-coder/bifrost/pull/112) by [0x5487](https://github.com/0x5487))

## Changed

- Drop `go.uber.org/automaxprocs` dependency ([#114](https://github.com/nite-coder/bifrost/pull/114) by [0x5487](https://github.com/0x5487))
- Drop Go v1.24 support ([#115](https://github.com/nite-coder/bifrost/pull/115) by [0x5487](https://github.com/0x5487))
- Translated the Hot Reload and Chunked Transfer architecture specification documentation into English ([#118](https://github.com/nite-coder/bifrost/pull/118) by [0x5487](https://github.com/0x5487))
- Refactor high-risk `cast.B2S` and `cast.S2B` usage to use stable conversions in non-hot-path code ([#123](https://github.com/nite-coder/bifrost/pull/123) by [0x5487](https://github.com/0x5487))
- rename `internal.runtime` package to `infra` ([#125](https://github.com/nite-coder/bifrost/pull/125) by [0x5487](https://github.com/0x5487))

## [0.9.0] (2026-03-01)

## Fixed

- Fixed goroutine leak during hot reload by properly closing `TimeCache`, `Resolver`, and `Upstream` resources ([#102](https://github.com/nite-coder/bifrost/pull/102) by [0x5487](https://github.com/0x5487))
- Fixed worker processes not starting with the configured user and group ([#104](https://github.com/nite-coder/bifrost/pull/104) by [0x5487](https://github.com/0x5487))
- Fixed various linter errors (funcorder, makezero, gosmopolitan, etc.) and improved code formatting project-wide ([#109](https://github.com/nite-coder/bifrost/pull/109) by [0x5487](https://github.com/0x5487))
- Fixed `dup2` syscall usage in worker file descriptor handling to use `golang.org/x/sys/unix` instead of `syscall` package for better cross-platform compatibility ([#110](https://github.com/nite-coder/bifrost/pull/110) by [0x5487](https://github.com/0x5487))
- Fixed unit tests failure on macOS due to Unix socket path length limits by using `os.TempDir()` instead of `t.TempDir()` ([#111](https://github.com/nite-coder/bifrost/pull/111) by [0x5487](https://github.com/0x5487))


## Changed

- Bump `hertz` to v0.10.4 ([#103](https://github.com/nite-coder/bifrost/pull/103) by [0x5487](https://github.com/0x5487))
- Remove `$upstream.conn_acquisition_time` directive logic to fix compatibility issues with upstream hertz ([#103](https://github.com/nite-coder/bifrost/pull/103) by [0x5487](https://github.com/0x5487))
- Migrate HTTP2 client/server to stdlib and remove hertz http2 package ([#105](https://github.com/nite-coder/bifrost/pull/105) by [0x5487](https://github.com/0x5487))
- Use `variable.GetString` for Nacos password configuration to support environment variables ([#106](https://github.com/nite-coder/bifrost/pull/106) by [0x5487](https://github.com/0x5487))
- Refactor middleware and balancer initialization to use explicit `Init()` calls instead of `init()` functions ([#107](https://github.com/nite-coder/bifrost/pull/107) by [0x5487](https://github.com/0x5487))
- Refactor consistent hashing into a separate `internal/pkg/consistent` package with improved performance, distribution quality, and weight-based support ([#108](https://github.com/nite-coder/bifrost/pull/108) by [0x5487](https://github.com/0x5487))

## [0.8.0] (2026-01-21)

### Added

- Add CodeWiki badge to README allowing users to analyze code via CodeWiki ([#92](https://github.com/nite-coder/bifrost/pull/92) by [0x5487](https://github.com/0x5487))
- Add `stdout` output option for `logging.output` configuration ([#95](https://github.com/nite-coder/bifrost/pull/95) by [0x5487](https://github.com/0x5487))
- Introduce `RegisterTyped` for type-safe middleware registration with `mapstructure` integration ([#96](https://github.com/nite-coder/bifrost/pull/96) by [0x5487](https://github.com/0x5487))
- Add `develop_balancer.md` guide for custom balancer development and update `develop_middleware.md` to reflect `RegisterTyped` usage ([#97](https://github.com/nite-coder/bifrost/pull/97) by [0x5487](https://github.com/0x5487))
- Add `buffering` middleware to support buffered transfer mode ([#98](https://github.com/nite-coder/bifrost/pull/98) by [0x5487](https://github.com/0x5487))
- Add OpenSpec proposal for OpenTelemetry metrics with OTLP push mode support ([#99](https://github.com/nite-coder/bifrost/pull/99) by [0x5487](https://github.com/0x5487))
- Fully implement OTLP push mode support using OpenTelemetry Metrics SDK. Configuration is aligned with Tracing, featuring automatic protocol inference.  Maintains backward compatibility with existing Prometheus pull mode and plugin metrics via a Prometheus bridge ([#100](https://github.com/nite-coder/bifrost/pull/100) by [0x5487](https://github.com/0x5487))

### Refactor

- Refactor all middlewares to use `RegisterTyped` for better type safety and simplified initialization ([#96](https://github.com/nite-coder/bifrost/pull/96) by [0x5487](https://github.com/0x5487))
- Enable chunked transfer by default for HTTP proxy client and remove obsolete `SetChunkedTransfer` and `experiment.chunked_transfer` configuration ([#98](https://github.com/nite-coder/bifrost/pull/98) by [0x5487](https://github.com/0x5487))

## Security

- Fix path traversal and injection vulnerability caused by incorrect URL encoding. Ensure non-ASCII characters and special delimiters (e.g., `%3F`, `%2F`) are properly escaped when forwarding requests to upstream. ([#93](https://github.com/nite-coder/bifrost/pull/93) by [0x5487](https://github.com/0x5487))
- Fix potential panic (DoS) in gRPC proxy when handling malformed payloads with declared length mismatch. ([#94](https://github.com/nite-coder/bifrost/pull/94) by [0x5487](https://github.com/0x5487))

## Fixed

- Fix gateway bugs: nil pointer dereference when proxy unavailable, timeout configuration copy-paste errors, Watch error handling, and balancer nil logging. ([#80](https://github.com/nite-coder/bifrost/pull/80) by [0x5487](https://github.com/0x5487))
- Fix upgrade order bug where WritePIDWithLock was called before Quit, causing lock contention. Add e2e upgrade tests and CI integration. ([#81](https://github.com/nite-coder/bifrost/pull/81) by [0x5487](https://github.com/0x5487))
- Fix race condition in `pkg/zero` package and improve test coverage. ([#83](https://github.com/nite-coder/bifrost/pull/83) by [0x5487](https://github.com/0x5487))
- Fix typo `ProviderOtions` to `ProviderOptions` in `pkg/config`. ([#84](https://github.com/nite-coder/bifrost/pull/84) by [0x5487](https://github.com/0x5487))

### Changed

- Adjust to modern foreground master-worker architecture ([#90](https://github.com/nite-coder/bifrost/pull/90) by [0x5487](https://github.com/0x5487))
- Optimize SDK usage to make it easier for developers to integrate bifrost sdk ([#90](https://github.com/nite-coder/bifrost/pull/90) by [0x5487](https://github.com/0x5487))
- Enhance hot upgrade reliability and PID file safety with atomic writes, file locking, readiness verification, and improved process lifecycle management. ([#79](https://github.com/nite-coder/bifrost/pull/79) by [0x5487](https://github.com/0x5487))
- Refactor `hashing` balancer to `chash` (Consistent Hashing) and optimize `roundrobin`, `random`, and `weighted` balancers with improved performance and thread-safety. ([#82](https://github.com/nite-coder/bifrost/pull/82) by [0x5487](https://github.com/0x5487))
- Improve `pkg/gateway` test coverage and code stability. ([#84](https://github.com/nite-coder/bifrost/pull/84) by [0x5487](https://github.com/0x5487))
- Refactor unit tests to use `assert.Eventually` instead of `time.Sleep` for better performance and reliability. ([#85](https://github.com/nite-coder/bifrost/pull/85) by [0x5487](https://github.com/0x5487))
- Bump `golangci-lint` to `v2.7.2` ([#85](https://github.com/nite-coder/bifrost/pull/85) by [0x5487](https://github.com/0x5487))
- Standardize error messages by lowercasing strings to follow Go idioms and optimize string formatting by replacing `fmt.Sprintf` with string concatenation. ([#86](https://github.com/nite-coder/bifrost/pull/86) by [0x5487](https://github.com/0x5487))
- Replace Unix socket with SIGHUP signal for upgrade mechanism to improve reliability. ([#87](https://github.com/nite-coder/bifrost/pull/87) by [0x5487](https://github.com/0x5487))
- Switch systemd service from `Type=forking` to `Type=notify` and add `sd_notify` support for reliable hot reload. ([#88](https://github.com/nite-coder/bifrost/pull/88) by [0x5487](https://github.com/0x5487))

## [0.7.0] (2025-12-25)

### Added

- Add `k8s` provider usage details to documentation  ([#74](https://github.com/nite-coder/bifrost/pull/74) by [0x5487](https://github.com/0x5487))

### Changed

- Enhance startup speed by concurrently loading services and upstreams. ([#76](https://github.com/nite-coder/bifrost/pull/76) by [0x5487](https://github.com/0x5487))
- Change balancer in upstream options and allow to pass params ([#68](https://github.com/nite-coder/bifrost/pull/68) by [0x5487](https://github.com/0x5487))
- Improve proxy update detection by hashing both target and tags ([#69](https://github.com/nite-coder/bifrost/pull/69) by [0x5487](https://github.com/0x5487))
- Drop Go v1.23 support ([#70](https://github.com/nite-coder/bifrost/pull/70) by [0x5487](https://github.com/0x5487))
- Replace bitnami redis cluster to offical redis docker image ([#71](https://github.com/nite-coder/bifrost/pull/71) by [0x5487](https://github.com/0x5487))
- Bump OpenTelemetry package to `v1.38.0` ([#72](https://github.com/nite-coder/bifrost/pull/72) by [0x5487](https://github.com/0x5487))
- Bump `k8s client sdk` to v0.33.6 ([#75](https://github.com/nite-coder/bifrost/pull/75) by [0x5487](https://github.com/0x5487))
- Bump `coraza-coreruleset` to v4.20.0 ([#77](https://github.com/nite-coder/bifrost/pull/77) by [0x5487](https://github.com/0x5487))

## [0.6.0] (2025-08-30)

### Added

- Use target host header when `pass_host_header` is false ([#51](https://github.com/nite-coder/bifrost/pull/51) by [0x5487](https://github.com/0x5487))
- Add `Compression` middleware to compress the response body using gzip ([#52](https://github.com/nite-coder/bifrost/pull/52) by [0x5487](https://github.com/0x5487))
- Enables you to skip defining a service when it’s unnecessary — just set the route’s service_id to `_` ([#53](https://github.com/nite-coder/bifrost/pull/53) by [0x5487](https://github.com/0x5487))
- Introducing a **balancer** that empowers you to design your own balancing algorithms ([#54](https://github.com/nite-coder/bifrost/pull/54) by [0x5487](https://github.com/0x5487))
- Upstream targets now feature tags, allowing you to build your own balancer ([#57](https://github.com/nite-coder/bifrost/pull/57) by [0x5487](https://github.com/0x5487))
- Go 1.25 is officially supported. Support for Go 1.23 will be discontinued with the next release. ([#62](https://github.com/nite-coder/bifrost/pull/62) by [0x5487](https://github.com/0x5487))
- Add the `grpc_status_code` to the `http_server_requests` metrics ([#66](https://github.com/nite-coder/bifrost/pull/66) by [0x5487](https://github.com/0x5487))
- Adding tracing support for gRPC services ([#67](https://github.com/nite-coder/bifrost/pull/67) by [0x5487](https://github.com/0x5487))

### Fixed

- Fixing the empty instance IP issue in Nacos service discovery ([#58](https://github.com/nite-coder/bifrost/pull/58) by [0x5487](https://github.com/0x5487))

### Changed

- Rename  `strategy` to `balancer` field in upstreams ([#55](https://github.com/nite-coder/bifrost/pull/55) by [0x5487](https://github.com/0x5487))
- Refactor middleware interface to allow multiple name per middleware ([#56](https://github.com/nite-coder/bifrost/pull/56) by [0x5487](https://github.com/0x5487))
- Enhancing OpenTelemetry gRPC Semantic Conventions ([#60](https://github.com/nite-coder/bifrost/pull/60) by [0x5487](https://github.com/0x5487))
- Update Get Started document ([#63](https://github.com/nite-coder/bifrost/pull/63) by [0x5487](https://github.com/0x5487))
- Allowing users to set the response size in bytes for the test server ([#64](https://github.com/nite-coder/bifrost/pull/64) by [0x5487](https://github.com/0x5487))
- Bump `hertz` to v0.10.1 ([#62](https://github.com/nite-coder/bifrost/pull/62) by [0x5487](https://github.com/0x5487))
- Bump `prometheus` to v1.23.0 ([#62](https://github.com/nite-coder/bifrost/pull/62) by [0x5487](https://github.com/0x5487))
- Bump `golangci-lint` to v2.4.0 ([#65](https://github.com/nite-coder/bifrost/pull/65) by [0x5487](https://github.com/0x5487))

## [0.5.0] (2025-06-28)

### Added

- Introduce PROXY protocol support for the server ([#33](https://github.com/nite-coder/bifrost/pull/33) by [0x5487](https://github.com/0x5487))
- Introduce `Coraza` web application firewall middleware ([#36](https://github.com/nite-coder/bifrost/pull/36) by [0x5487](https://github.com/0x5487))
- Introduce `k8s`service discovery provider ([#37](https://github.com/nite-coder/bifrost/pull/37) by [0x5487](https://github.com/0x5487))
- Introduce `$http.request.cookie.<key>` directive ([#46](https://github.com/nite-coder/bifrost/pull/46) by [0x5487](https://github.com/0x5487))
- Introduce `pass_host_header` service optoins (default: `true`). Allow to forward client `host` header to upstream ([#48](https://github.com/nite-coder/bifrost/pull/48) by [0x5487](https://github.com/0x5487))

### Fixed

- Fixed a race condition caused by the reuse of app.RequestContext, which typically occurred when one or more upstream targets were unavailable ([#32](https://github.com/nite-coder/bifrost/pull/32) by [0x5487](https://github.com/0x5487))
- Fixed a case sensitive issue in `variable` package ([#35](https://github.com/nite-coder/bifrost/pull/35) by [0x5487](https://github.com/0x5487))

### Changed

- rename `redirect_stderr` to `disable_redirect_stderr` and allow to redirect stderr by default ([#39](https://github.com/nite-coder/bifrost/pull/39) by [0x5487](https://github.com/0x5487))
- improve `variable.HTTPRequestMethod` performance ([#41](https://github.com/nite-coder/bifrost/pull/41) by [0x5487](https://github.com/0x5487))
- struct alignment for better performance and lower memory usage ([#42](https://github.com/nite-coder/bifrost/pull/42) by [0x5487](https://github.com/0x5487))
- improve client cancel request when context is Canceled ([#45](https://github.com/nite-coder/bifrost/pull/45) by [0x5487](https://github.com/0x5487))
- allow to forward client `host` header to upstream ([#47](https://github.com/nite-coder/bifrost/pull/47) by [0x5487](https://github.com/0x5487))
- rename `num_loops` to `event_loops` ([#50](https://github.com/nite-coder/bifrost/pull/50) by [0x5487](https://github.com/0x5487))
- Improve `router` package test coverage. ([#34](https://github.com/nite-coder/bifrost/pull/34) by [0x5487](https://github.com/0x5487))
- Add `coraza` middleware document ([#36](https://github.com/nite-coder/bifrost/pull/36) by [0x5487](https://github.com/0x5487))
- Add description for middleware document ([#40](https://github.com/nite-coder/bifrost/pull/40) by [0x5487](https://github.com/0x5487))
- Add `$server_id` directive
- Bump OpenTelemetry package to `v1.36.0` ([#43](https://github.com/nite-coder/bifrost/pull/43) by [0x5487](https://github.com/0x5487))
- Bump Hertz package to `v0.10.0` ([#44](https://github.com/nite-coder/bifrost/pull/44) by [0x5487](https://github.com/0x5487))

## 0.4.0 (2025-05-14)

### **Features**

- Introduce `$http.request.body.json.<key>` directive, which get values from a json document in request body
- Introduce `$http.response.body.json.<key>` directive, which get values from a json document in response body
- Introduce `http_service_open_connections` metric for bifrost service in [[#13](https://github.com/nite-coder/bifrost/pull/13)]
- Introduce `http_server_open_connections` metric for bifrost server in [[#14](https://github.com/nite-coder/bifrost/pull/14)]
- Introduce `$upstream.conn_acquisition_time` directive, which indicates the time taken to get the upstream connection in [[#15](https://github.com/nite-coder/bifrost/pull/15)]
- Introduce service discovery provider in [[#18](https://github.com/nite-coder/bifrost/pull/18)]
- Introduce `dns` service discovery provider in [[#19](https://github.com/nite-coder/bifrost/pull/19)]
- Introduce `nacos` service discovery provider in [[#26](https://github.com/nite-coder/bifrost/pull/26)]
- Add `Set` function to redis connector
- Introduce `ip_restriction` middleware in [[#22](https://github.com/nite-coder/bifrost/pull/22)]
- Introduce `ua_restriction` middleware in [[#23](https://github.com/nite-coder/bifrost/pull/23)]
- Introduce `tags` for routes in [[#24](https://github.com/nite-coder/bifrost/pull/24)]
- Introduce `redirect_stderr` field for logging
- Experiment: Introduce `chunked_transfer` option

### **Bug Fixes**

- When the service encounters a `no free connections available to host` error, return HTTP status code `500` instead of `502`
- During the upgrade process, existing connections will be gracefully closed.
- `$http.start` and `$http.finish` need to be unix micro time when working with `ResponseTransformer` middleware

### **Refactor**

- move `fail_timeout` and `max_fails` from target to upstream level (passive healthcheck) in [[#17](https://github.com/nite-coder/bifrost/pull/17)]
- change `resolver` to support multiple dns servers, order, and hostfile, timeout in [[#18](https://github.com/nite-coder/bifrost/pull/18)] [[#20](https://github.com/nite-coder/bifrost/pull/20)]
- rename `http_status_code`, `http_content_type`, `http_response_body` to `rejected_http_status_code`, `rejected_http_content_type`, `rejected_http_response_body` for `rate_limit` middleware in [[#21](https://github.com/nite-coder/bifrost/pull/21)]
- Use `go safety.Go` to run goroutine.
- Stop logging errors when the upstream is unavailable (returns HTTP 503)
- redesign redis rate limit middleware and improve performance

### **Test**

- Improve `middlware(mirror)` package test coverage.

### **Chore**

- Bump Hertz package to `v0.9.7`

## 0.3.0 (2025-03-29)

### **Features**

- Introduce the `cors`, `parallel` middlewares.
- Introduce `set` options for `request_transformer` and `response_transformer` middlewares.
- [[#10](https://github.com/nite-coder/bifrost/pull/10)] Introduce `nacos` config provider.
- Introduce `watch` field for file provider.
- Introduce `TestAndSkipResovler` function for config package.
- Introduce `Default` object for configuration file.
- Introduce `trusted_cidrs` and `remote_ip_headers` field for servers options.
- Introduce the `connector` package, which manages third-party connections and can be utilized by middlewares.
- Introduce the `$env` directive, which allow to get value from environment variable.

### **Bug Fixes**

- Fix systemd unit file.  No more `Can't open PID file` error
- Fix validation of service URL when using IP address
- Fix spelling error in `window_size` field for`rate_limit` middleware.
- Fix regex path order issue for routes.
- Fix accuracy of `http_bifrost_request_duration` metric.
- Fix dynamic service has been executed many times.
- Fix multiple server with the same route path.
- Fix goroutine leak in service request.
- Fix issue where panic recovery does not return HTTP status 500
- Fix FD leak issue

### **Refactor**

- Redesigned the `setvars` middleware to support the `default` field.
- The `params` field of middlewares has been changed to the `any` type.
- Enhance validation of `upstreams`, `middlewares`, `services` in the config package.
- Remove `skip_test` from resolver.
- Require `root` permissions to run as daemon.
- Redesign resolver system to support multiple resolvers.
- rename `statusCode` to `status_code` and add `service_id`, `route_id` in http_server_requests metric.

### **Test**

- Improve `router`, `zero`, `gateway`, `config`, `tracer(prometheus)` `provider`, `proxy(websocket)` package test coverage.

### **Documents**

- Add `user_group`, `gopool` objects in configuration.
- Add new `Providers` document.

### **Chore**

- Bump Hertz package to `v0.9.6`
- Bump Prometheus package to `v1.21.1`

## 0.2.0 (2024-02-14)

### **Features**

- Automatically load configuration from the default path when the config path is empty.
- Added support for systemd init scripts.
- Enabled handling of `SIGUSR1` signals for logging purposes.
- Introduce the `route` field in routes.
- Introduce the `observability` field in servers options.
- Introduce the `$error.type`, `$error.message`, `$trace_id`, `$http.request.query.<key>` directive.
- `Addprefix`,`Replacepath` and `Setvars` middlewares can use directive
- Add additional validations when running the -t flag via CLI.

### **Bug Fixes**

- Resolved issues with the order of routes.
- Fixed an unknown server name issue in Prometheus.
- Ensured validation of `server_id` in Prometheus configuration.
- Allowed tracing endpoints using IP addresses.
- Corrected inaccurate configuration validation.
- Prevented access log tracer from being added to the server multiple times.
- Added support for trailing slashes in paths.
- Corrected the order of regex routes when methods are used.
- Ensured `response_transformer` execution after requests
- the server id is missing when validating middleware in server options

### **Refactor**

- Enhanced DNS resolver to update upstreams.
- Excluded reading subdirectories in paths when using the file provider.
- the `tracing` middleware is removed.
- Updated metric endpoint to follow semantic conventions.
- Allow the `hash_on` field in upstream to support all directives.
- Move router from `gateway` package to `router` package

### **Chore**

- Updated Hertz package to `v0.9.5`
- Updated the minimum required Go version to `v1.23`

### **Pull Requests**

- [[#7](https://github.com/nite-coder/bifrost/pull/7)] Upgraded and renamed access log directives.
- [[#8](https://github.com/nite-coder/bifrost/pull/8)] Introduced a new `response-transformer` middleware.

## 0.1.0 (2024-12-22)

- all features are implemented and allow for previewing
