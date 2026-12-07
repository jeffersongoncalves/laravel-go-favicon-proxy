package faviconproxy_test

import (
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	fp "github.com/jeffersongoncalves/laravel-go-favicon-proxy"
)

func TestHostnames(t *testing.T) {
	for domain, want := range map[string]bool{
		"example.com":           true,
		"a-b.example.co.uk":     true,
		"localhost":             true,
		"":                      false,
		"-bad.com":              false,
		"a..b":                  false,
		"evil.com/path":         false,
		strings.Repeat("a", 64): false,
	} {
		if got := fp.IsHostname(domain); got != want {
			t.Errorf("IsHostname(%q) = %v", domain, got)
		}
	}
}

func TestCachesHitsAndMissesAndRejectsSVGAndLarge(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{fp.New(func(cfg *fp.Config) { cfg.MaxBytes = 10 })}})
	fake := httpclienttest.New(client).
		Respond("*domain=ok.com*", httpclienttest.Text("PNGDATA").WithHeader("Content-Type", "image/png")).
		Respond("*domain=svg.com*", httpclienttest.Text("<svg/>").WithHeader("Content-Type", "image/svg+xml")).
		Respond("*domain=big.com*", httpclienttest.Text(strings.Repeat("x", 11)).WithHeader("Content-Type", "image/png")).
		Respond("*domain=none.com*", httpclienttest.Status(404))
	ctx := client.Context()
	proxy := fp.From(ctx)

	icon := proxy.Icon(ctx, "OK.com")
	if icon == nil || string(icon.Body) != "PNGDATA" || icon.ContentType != "image/png" {
		t.Fatalf("icon = %+v", icon)
	}
	if proxy.Icon(ctx, "ok.com") == nil {
		t.Error("cached hit lost")
	}
	for _, domain := range []string{"svg.com", "big.com", "none.com", "none.com", "not a domain"} {
		if proxy.Icon(ctx, domain) != nil {
			t.Errorf("%s served an icon", domain)
		}
	}

	fake.AssertSentCount(4) // hit and miss are cached, invalid never fetched
	sent := fake.Sent()[0]
	if !strings.HasPrefix(sent.URL, "https://www.google.com/s2/favicons?") || !strings.Contains(sent.URL, "sz=64") {
		t.Errorf("URL = %s", sent.URL)
	}
}

func TestRouteServesIconsAndFallsBackToATransparentPNG(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{fp.New()}})
	httpclienttest.New(client).Respond("*domain=ok.com*", httpclienttest.Text("PNGDATA").WithHeader("Content-Type", "image/png"))

	res := client.Get("/favicon-proxy?domain=-invalid-").AssertOK().AssertHeader("Content-Type", "image/png")
	if res.Body != string(fp.TransparentPNG) {
		t.Errorf("fallback body = %q", res.Body)
	}
	res = client.Get("/favicon-proxy?domain=ok.com").AssertOK().AssertHeader("X-Content-Type-Options", "nosniff")
	if res.Body != "PNGDATA" {
		t.Errorf("icon body = %q", res.Body)
	}
}
