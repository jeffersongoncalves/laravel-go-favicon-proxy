// Package faviconproxy is a same-origin favicon proxy for Laravel for Go: it fetches a domain's
// icon from an upstream (Google's favicon service by default), caches hits for days and misses
// for hours, serves only raster images under a size cap, and falls back to a transparent 1×1 PNG.
package faviconproxy

import (
	"context"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/httpclient"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// TransparentPNG is the 1×1 transparent PNG served when there's no icon.
var TransparentPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\nIDATx\x9cc\x00\x01\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82")

// allowedTypes are raster types only: an SVG served same-origin can carry <script> (stored XSS).
var allowedTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon", "image/vnd.microsoft.icon"}

// Config holds the package settings.
type Config struct {
	Enabled  bool   // FAVICON_PROXY_ENABLED, default true: register the route
	Path     string // FAVICON_PROXY_PATH, default "favicon-proxy"
	Throttle int    // FAVICON_PROXY_THROTTLE, requests per minute per client, default 120; 0 = off
	Endpoint string // FAVICON_PROXY_ENDPOINT, default "https://www.google.com/s2/favicons"
	// Query parameter carrying the domain, on the upstream and on the route. Default "domain".
	Query            string
	Size             int           // FAVICON_PROXY_SIZE (sz upstream), default 64
	Timeout          time.Duration // FAVICON_PROXY_TIMEOUT (seconds), default 6
	MaxBytes         int           // FAVICON_PROXY_MAX_BYTES, default 102400
	CacheFor         time.Duration // FAVICON_PROXY_CACHE_DAYS, default 30
	NegativeCacheFor time.Duration // FAVICON_PROXY_NEGATIVE_CACHE_HOURS, default 6
}

// DefaultConfig is the config without env vars.
func DefaultConfig() Config {
	return Config{
		Enabled: true, Path: "favicon-proxy", Throttle: 120,
		Endpoint: "https://www.google.com/s2/favicons", Query: "domain", Size: 64,
		Timeout: 6 * time.Second, MaxBytes: 102400,
		CacheFor: 30 * 24 * time.Hour, NegativeCacheFor: 6 * time.Hour,
	}
}

// Icon is a cached icon.
type Icon struct {
	Body        []byte
	ContentType string
}

type cached struct {
	icon *Icon
	at   time.Time
}

// Proxy is the favicon fetcher, with a per-process cache.
type Proxy struct {
	configure []func(cfg *Config)
	config    Config

	mu    sync.Mutex
	cache map[string]cached // ponytail: per-process cache, no cross-worker stampede lock; move to the cache store + a lock if needed
}

// New returns the package. configure runs after the env vars.
func New(configure ...func(cfg *Config)) *Proxy {
	cfg := DefaultConfig()
	for _, c := range configure {
		c(&cfg)
	}
	return &Proxy{configure: configure, config: cfg, cache: map[string]cached{}}
}

// WithConfig returns a proxy with cfg as is, for use outside the framework's Register.
func WithConfig(cfg Config) *Proxy { return &Proxy{config: cfg, cache: map[string]cached{}} }

// Register reads FAVICON_PROXY_* and adds the route (GET /<path>?domain=..., named
// favicon-proxy), throttled per client.
func (p *Proxy) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := DefaultConfig()
	cfg.Enabled = env.Bool("FAVICON_PROXY_ENABLED", cfg.Enabled)
	cfg.Path = env.String("FAVICON_PROXY_PATH", cfg.Path)
	cfg.Throttle = env.Int("FAVICON_PROXY_THROTTLE", cfg.Throttle)
	cfg.Endpoint = env.String("FAVICON_PROXY_ENDPOINT", cfg.Endpoint)
	cfg.Size = env.Int("FAVICON_PROXY_SIZE", cfg.Size)
	cfg.Timeout = time.Duration(env.Int("FAVICON_PROXY_TIMEOUT", 6)) * time.Second
	cfg.MaxBytes = env.Int("FAVICON_PROXY_MAX_BYTES", cfg.MaxBytes)
	cfg.CacheFor = time.Duration(env.Int("FAVICON_PROXY_CACHE_DAYS", 30)) * 24 * time.Hour
	cfg.NegativeCacheFor = time.Duration(env.Int("FAVICON_PROXY_NEGATIVE_CACHE_HOURS", 6)) * time.Hour
	for _, c := range p.configure {
		c(&cfg)
	}
	p.mu.Lock()
	p.config, p.cache = cfg, map[string]cached{}
	p.mu.Unlock()

	app.Services(p)
	if cfg.Enabled {
		app.Web(func(route *routing.Router, _ *config.Config) {
			r := route.Get("/"+strings.TrimLeft(cfg.Path, "/"), p.Handle).Name("favicon-proxy")
			if cfg.Throttle > 0 {
				r.Middleware(middleware.ThrottlePerMinute(cfg.Throttle).WithBucket("favicon-proxy"))
			}
		})
	}
	return nil
}

// From resolves the registered proxy.
func From(ctx context.Context) *Proxy { return laravel.ServicesOf[*Proxy](ctx) }

// Icon returns the icon for a domain, or nil (invalid domain, upstream miss or failure,
// non-raster or oversized). Hits are cached for CacheFor, misses for NegativeCacheFor.
func (p *Proxy) Icon(ctx context.Context, domain string) *Icon {
	domain = strings.ToLower(domain)
	if !IsHostname(domain) {
		return nil
	}
	p.mu.Lock()
	hit, ok := p.cache[domain]
	p.mu.Unlock()
	if ok {
		ttl := p.config.NegativeCacheFor
		if hit.icon != nil {
			ttl = p.config.CacheFor
		}
		if time.Since(hit.at) < ttl {
			return hit.icon
		}
	}
	icon := p.fetch(ctx, domain)
	p.mu.Lock()
	p.cache[domain] = cached{icon, time.Now()}
	p.mu.Unlock()
	return icon
}

func (p *Proxy) fetch(ctx context.Context, domain string) *Icon {
	res, err := httpclient.BaseURL("").Timeout(p.config.Timeout).
		Query(url.Values{p.config.Query: {domain}, "sz": {strconv.Itoa(p.config.Size)}}).
		Get(ctx, p.config.Endpoint)
	// ponytail: the body is buffered before the size check; the Content-Length check covers honest upstreams.
	if err != nil || !res.Successful() || len(res.Body) == 0 || len(res.Body) > p.config.MaxBytes {
		return nil
	}
	if n, err := strconv.Atoi(res.Header.Get("Content-Length")); err == nil && n > p.config.MaxBytes {
		return nil
	}
	contentType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || !slices.Contains(allowedTypes, contentType) {
		return nil
	}
	return &Icon{Body: res.Body, ContentType: contentType}
}

// IsHostname is PHP's FILTER_VALIDATE_DOMAIN + FILTER_FLAG_HOSTNAME: dot-separated labels of
// letters, digits and inner hyphens, each ≤ 63 chars, ≤ 253 in total.
func IsHostname(domain string) bool {
	if domain == "" || len(domain) > 253 {
		return false
	}
	for label := range strings.SplitSeq(domain, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range []byte(label) {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// Handle is the route handler: /favicon-proxy?domain=example.com. Use it on your own route
// when FAVICON_PROXY_ENABLED is false.
func (p *Proxy) Handle(r *web.Request) *web.Response {
	icon := p.Icon(r, r.URL.Query().Get(p.config.Query))
	if icon == nil {
		return image(TransparentPNG, "image/png", http.Header{"Cache-Control": {"public, max-age=86400"}})
	}
	return image(icon.Body, icon.ContentType, http.Header{
		"X-Content-Type-Options": {"nosniff"},
		"Cache-Control":          {"public, max-age=2592000, immutable"},
	})
}

func image(body []byte, contentType string, header http.Header) *web.Response {
	header.Set("Content-Type", contentType)
	return &web.Response{Status: http.StatusOK, Header: header, Body: body}
}
