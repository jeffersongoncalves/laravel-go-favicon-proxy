![Laravel Go Favicon Proxy](banners/laravel-go-favicon-proxy.png)

# Laravel Go Favicon Proxy

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-favicon-proxy?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-favicon-proxy/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-favicon-proxy/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-favicon-proxy/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-favicon-proxy?style=flat-square)](LICENSE.md)

A same-origin favicon proxy for [Laravel for Go](https://go.laravel.com):

- fetches a domain's icon from an upstream (Google's favicon service by default);
- caches hits for days and misses for hours;
- serves only raster images (no SVG: same-origin SVG can carry `<script>`) under a size cap;
- falls back to a transparent 1×1 PNG.

Go port of [jeffersongoncalves/laravel-favicon-proxy](https://github.com/jeffersongoncalves/laravel-favicon-proxy).

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-favicon-proxy
```

```go
import faviconproxy "github.com/jeffersongoncalves/laravel-go-favicon-proxy"

laravel.Options{
	Packages: []laravel.Package{faviconproxy.New()},
}
```

Registering adds `GET /favicon-proxy?domain=example.com` (named `favicon-proxy`), throttled per client:

```html
<img src="/favicon-proxy?domain=github.com" width="16" height="16" alt="">
```

## Configuration

| Env | Default | Meaning |
|---|---|---|
| `FAVICON_PROXY_ENABLED` | `true` | Register the route (`false`: mount `proxy.Handle` yourself) |
| `FAVICON_PROXY_PATH` | `favicon-proxy` | Route path |
| `FAVICON_PROXY_THROTTLE` | `120` | Requests per minute per client; `0` = off |
| `FAVICON_PROXY_ENDPOINT` | `https://www.google.com/s2/favicons` | Upstream |
| `FAVICON_PROXY_SIZE` | `64` | Icon size (`sz` upstream) |
| `FAVICON_PROXY_TIMEOUT` | `6` | Upstream timeout, seconds |
| `FAVICON_PROXY_MAX_BYTES` | `102400` | Larger icons are dropped |
| `FAVICON_PROXY_CACHE_DAYS` | `30` | How long a hit is cached |
| `FAVICON_PROXY_NEGATIVE_CACHE_HOURS` | `6` | How long a miss is cached |

The query parameter name is `Query` in code (default `domain`).

## Usage in code

```go
icon := faviconproxy.From(r).Icon(r, "github.com") // *Icon{Body, ContentType} or nil
```

`Icon` returns nil for an invalid domain, an upstream miss or failure, a non-raster type or an oversized icon: a proxy has nothing to report beyond "no icon", so there is no `error`. `IsHostname` (PHP's `FILTER_VALIDATE_DOMAIN` + `FILTER_FLAG_HOSTNAME`) is exported too.

The cache is per process, in memory (PHP uses the cache store and a lock against stampedes).

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
