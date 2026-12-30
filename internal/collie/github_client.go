package collie

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	githubListTTL   = 60 * time.Second
	githubDetailTTL = 60 * time.Second
	githubCITTL     = 60 * time.Second
	githubStaleTTL  = 10 * time.Minute
	githubMaxBody   = 4 << 20
)

type githubResponse struct {
	data       []byte
	next       bool
	etag       string
	expires    time.Time
	staleUntil time.Time
}

type githubClient struct {
	mu         sync.Mutex
	transport  http.RoundTripper
	pool       *http.Transport
	proxy      *url.URL
	cache      map[string]githubResponse
	refreshing map[string]bool
	size       int
	retryAt    time.Time
}

type githubSession struct {
	*githubClient
	token string
}

func githubProxy(ctx context.Context) (*url.URL, string) {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			if !strings.Contains(raw, "://") {
				raw = "http://" + raw
			}
			u, err := url.Parse(raw)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
				return nil, "proxy_error"
			}
			return u, ""
		}
	}
	const addr = "127.0.0.1:18793"
	d := net.Dialer{Timeout: 150 * time.Millisecond}
	if c, err := d.DialContext(ctx, "tcp", addr); err == nil {
		c.Close()
		return &url.URL{Scheme: "http", Host: addr}, ""
	}
	return nil, ""
}

func sameGithubProxy(a, b *url.URL) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.String() == b.String()
}

func githubNext(links []string) bool {
	for _, line := range links {
		for _, link := range strings.Split(line, ",") {
			for _, attr := range strings.Split(link, ";")[1:] {
				if strings.TrimSpace(attr) == `rel="next"` {
					return true
				}
			}
		}
	}
	return false
}

func (c *githubClient) remember(path string, v githubResponse) {
	if c.cache == nil {
		c.cache = make(map[string]githubResponse)
	}
	c.size -= len(c.cache[path].data)
	delete(c.cache, path)
	for len(c.cache) >= 128 || c.size+len(v.data) > 16<<20 {
		var oldest string
		for k, e := range c.cache {
			if oldest == "" || e.expires.Before(c.cache[oldest].expires) {
				oldest = k
			}
		}
		c.size -= len(c.cache[oldest].data)
		delete(c.cache, oldest)
	}
	c.cache[path] = v
	c.size += len(v.data)
}

func githubRetry(h http.Header, now time.Time) time.Time {
	raw := h.Get("Retry-After")
	if seconds, err := strconv.ParseUint(raw, 10, 32); err == nil {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(raw); err == nil {
		return at
	}
	if h.Get("X-RateLimit-Remaining") == "0" {
		if sec, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return time.Unix(sec, 0)
		}
	}
	return now.Add(time.Minute)
}

// Only relative, locally constructed paths are accepted. Link is a pagination
// indicator, never a request target. No upstream body or transport error is logged.
func (s githubSession) get(ctx context.Context, path string, ttl time.Duration) (githubResponse, string) {
	var empty githubResponse
	c := s.githubClient
	c.mu.Lock()
	old, hasOld := c.cache[path]
	now := time.Now()
	if ttl > 0 && hasOld && now.Before(old.expires) {
		c.mu.Unlock()
		return old, ""
	}
	if ttl > 0 && hasOld && old.data != nil && !old.expires.IsZero() && now.Before(old.staleUntil) {
		startRefresh := !now.Before(c.retryAt) && !c.refreshing[path]
		if startRefresh {
			if c.refreshing == nil {
				c.refreshing = make(map[string]bool)
			}
			c.refreshing[path] = true
		}
		c.mu.Unlock()
		if startRefresh {
			go func() {
				defer func() {
					c.mu.Lock()
					delete(c.refreshing, path)
					c.mu.Unlock()
				}()
				bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				s.fetch(bgCtx, path, ttl, old)
			}()
		}
		return old, ""
	}
	if now.Before(c.retryAt) {
		c.mu.Unlock()
		return empty, "rate_limited"
	}
	c.mu.Unlock()
	return s.fetch(ctx, path, ttl, old)
}

func (s githubSession) fetch(ctx context.Context, path string, ttl time.Duration, old githubResponse) (githubResponse, string) {
	var empty githubResponse
	if !strings.HasPrefix(path, "/") {
		return empty, "invalid_request"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com"+path, nil)
	if err != nil {
		return empty, "invalid_request"
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Collie-Hub")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	if ttl > 0 && old.etag != "" {
		req.Header.Set("If-None-Match", old.etag)
	}
	c := s.githubClient
	c.mu.Lock()
	transport := c.transport
	c.mu.Unlock()
	proxied := false
	if transport == nil {
		proxy, code := githubProxy(ctx)
		if code != "" {
			return empty, code
		}
		proxied = proxy != nil
		c.mu.Lock()
		if c.transport != nil {
			transport = c.transport
		} else {
			if c.pool == nil || !sameGithubProxy(proxy, c.proxy) {
				if c.pool != nil {
					c.pool.CloseIdleConnections()
				}
				c.proxy = proxy
				c.pool = &http.Transport{
					Proxy: http.ProxyURL(proxy), ForceAttemptHTTP2: true,
					MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 60 * time.Second,
					TLSHandshakeTimeout: 10 * time.Second,
				}
			}
			transport = c.pool
		}
		c.mu.Unlock()
	}
	client := http.Client{Timeout: 12 * time.Second, Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		if proxied {
			return empty, "proxy_error"
		}
		return empty, "github_unreachable"
	}
	defer resp.Body.Close()
	now := time.Now()
	switch resp.StatusCode {
	case 304:
		if ttl == 0 || old.data == nil {
			return empty, "github_response"
		}
		old.expires = now.Add(ttl)
		old.staleUntil = now.Add(githubStaleTTL)
		c.mu.Lock()
		c.remember(path, old)
		c.mu.Unlock()
		return old, ""
	case 401:
		return empty, "invalid_token"
	case 403, 429:
		if resp.StatusCode == 403 && resp.Header.Get("Retry-After") == "" && resp.Header.Get("X-RateLimit-Remaining") != "0" {
			return empty, "github_forbidden"
		}
		retryAt := githubRetry(resp.Header, now)
		c.mu.Lock()
		c.retryAt = retryAt
		c.mu.Unlock()
		return empty, "rate_limited"
	case 404:
		return empty, "github_not_found"
	case 407:
		return empty, "proxy_error"
	case 200:
	default:
		return empty, "github_response"
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, githubMaxBody+1))
	if err != nil || len(data) > githubMaxBody || (len(s.token) >= 8 && bytes.Contains(data, []byte(s.token))) {
		return empty, "github_response"
	}
	result := githubResponse{
		data:       data,
		next:       githubNext(resp.Header.Values("Link")),
		etag:       resp.Header.Get("ETag"),
		expires:    now.Add(ttl),
		staleUntil: now.Add(githubStaleTTL),
	}
	if ttl > 0 {
		c.mu.Lock()
		c.remember(path, result)
		c.mu.Unlock()
	}
	return result, ""
}
