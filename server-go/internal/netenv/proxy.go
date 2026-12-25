package netenv

import (
	"context"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type resolveCall struct {
	done           chan struct{}
	url            string
	err            error
	leaderCanceled bool
}

type resolver struct {
	mu          sync.Mutex
	environment func() []string
	registry    func() (bool, string)
	dial        func(context.Context, string, string) (net.Conn, error)
	now         func() time.Time
	cached      bool
	cachedAt    time.Time
	cachedURL   string
	inflight    *resolveCall
}

var systemResolver = &resolver{environment: os.Environ, registry: readWindowsProxy, dial: (&net.Dialer{Timeout: time.Second}).DialContext, now: time.Now}

func ResolveSystemProxy(ctx context.Context) (string, error) { return systemResolver.resolve(ctx) }

func (r *resolver) resolve(ctx context.Context) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		r.mu.Lock()
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return "", err
		}
		now := r.now()
		if r.cached && now.Sub(r.cachedAt) < 30*time.Second {
			cachedURL := r.cachedURL
			r.mu.Unlock()
			return cachedURL, nil
		}
		if call := r.inflight; call != nil {
			r.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-call.done:
			}
			if call.leaderCanceled {
				continue
			}
			return call.url, call.err
		}
		call := &resolveCall{done: make(chan struct{})}
		r.inflight = call
		envFn, regFn, dialFn, nowFn := r.environment, r.registry, r.dial, r.now
		r.mu.Unlock()

		var resolved string
		var resolveErr error
		var leaderCanceled bool
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					r.mu.Lock()
					if r.inflight == call {
						r.inflight = nil
					}
					call.leaderCanceled = true
					close(call.done)
					r.mu.Unlock()
					panic(rec)
				}
			}()
			resolved, resolveErr, leaderCanceled = probeSystemProxy(ctx, envFn, regFn, dialFn)
			r.mu.Lock()
			if !leaderCanceled && resolveErr == nil && r.inflight == call {
				r.cached = true
				r.cachedAt = nowFn()
				r.cachedURL = resolved
			}
			call.url = resolved
			call.err = resolveErr
			call.leaderCanceled = leaderCanceled
			if r.inflight == call {
				r.inflight = nil
			}
			close(call.done)
			r.mu.Unlock()
		}()
		if leaderCanceled {
			return "", resolveErr
		}
		return resolved, resolveErr
	}
}

func probeSystemProxy(
	ctx context.Context,
	envFn func() []string,
	regFn func() (bool, string),
	dialFn func(context.Context, string, string) (net.Conn, error),
) (string, error, bool) {
	proxies := environmentProxies(envFn())
	if len(proxies) == 0 {
		enabled, server := regFn()
		proxies = registryProxies(enabled, server)
	}
	resolved := ""
	for _, candidate := range proxyCandidates(proxies) {
		u, err := url.Parse(candidate)
		if err != nil || u.Hostname() == "" || u.Port() == "" {
			continue
		}
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		conn, err := dialFn(ctx, "tcp", net.JoinHostPort(u.Hostname(), u.Port()))
		if err == nil {
			_ = conn.Close()
			resolved = candidate
			break
		}
		if err := ctx.Err(); err != nil {
			return "", err, true
		}
	}
	return resolved, nil, false
}

func environmentProxies(environment []string) map[string]string {
	proxies := map[string]string{}
	cgi := false
	for _, entry := range environment {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if name == "REQUEST_METHOD" {
			cgi = true
		}
		if len(name) >= 6 && strings.HasSuffix(strings.ToLower(name), "_proxy") && value != "" {
			proxies[strings.ToLower(name[:len(name)-6])] = value
		}
	}
	if cgi {
		delete(proxies, "http")
	}
	for _, entry := range environment {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if len(name) >= 6 && strings.HasSuffix(name, "_proxy") {
			key := strings.ToLower(name[:len(name)-6])
			if value == "" {
				delete(proxies, key)
			} else {
				proxies[key] = value
			}
		}
	}
	return proxies
}

func registryProxies(enabled bool, server string) map[string]string {
	proxies := map[string]string{}
	if !enabled {
		return proxies
	}
	if !strings.ContainsAny(server, "=;") {
		server = "http=" + server + ";https=" + server + ";ftp=" + server
	}
	for _, part := range strings.Split(server, ";") {
		protocol, address, ok := strings.Cut(part, "=")
		if !ok {
			break
		}
		if !strings.Contains(address, "://") {
			switch protocol {
			case "http", "https", "ftp":
				address = "http://" + address
			case "socks":
				address = "socks://" + address
			}
		}
		proxies[protocol] = address
	}
	if socks := proxies["socks"]; socks != "" {
		if strings.HasPrefix(socks, "socks://") {
			socks = "socks4://" + strings.TrimPrefix(socks, "socks://")
		}
		for _, protocol := range []string{"http", "https"} {
			if proxies[protocol] == "" {
				proxies[protocol] = socks
			}
		}
	}
	return proxies
}

func proxyCandidates(proxies map[string]string) []string {
	var out []string
	for _, key := range []string{"https", "http"} {
		raw := proxies[key]
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
			continue
		}
		if len(out) == 0 || out[0] != raw {
			out = append(out, raw)
		}
	}
	return out
}
