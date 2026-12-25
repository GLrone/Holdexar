package steamevents

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type rewriteToServerTransport struct {
	target *url.URL
	base   http.RoundTripper
	check  func(*http.Request)
}

func (t rewriteToServerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.check != nil {
		t.check(r)
	}
	cloned := r.Clone(r.Context())
	cloned.URL.Scheme = t.target.Scheme
	cloned.URL.Host = t.target.Host
	cloned.Host = t.target.Host
	return t.base.RoundTrip(cloned)
}

func TestDocumentClientFetchLanguageRoutingAndHeaders(t *testing.T) {
	var seenLocales []string
	var seenAgents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/doc/marketing/upcoming_events" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		locale := r.URL.Query().Get("l")
		seenLocales = append(seenLocales, locale)
		seenAgents = append(seenAgents, r.Header.Get("User-Agent"))
		_, _ = w.Write([]byte("<h2>Sale | " + locale + "</h2>"))
	}))
	defer srv.Close()

	targetURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := documentClient{&http.Client{
		Transport: rewriteToServerTransport{
			target: targetURL,
			base:   srv.Client().Transport,
			check: func(r *http.Request) {
				if r.URL.Scheme != "https" || r.URL.Host != sourceHost {
					t.Errorf("unexpected outbound URL %s", r.URL.String())
				}
			},
		},
	}}

	enBody, err := client.Fetch(context.Background(), "en")
	if err != nil || enBody != "<h2>Sale | english</h2>" {
		t.Fatalf("Fetch(en) = (%q, %v)", enBody, err)
	}
	zhBody, err := client.Fetch(context.Background(), "zh")
	if err != nil || zhBody != "<h2>Sale | schinese</h2>" {
		t.Fatalf("Fetch(zh) = (%q, %v)", zhBody, err)
	}
	defaultBody, err := client.Fetch(context.Background(), "fr")
	if err != nil || defaultBody != "<h2>Sale | english</h2>" {
		t.Fatalf("Fetch(fr fallback) = (%q, %v)", defaultBody, err)
	}
	if len(seenLocales) != 3 || seenLocales[0] != "english" || seenLocales[1] != "schinese" || seenLocales[2] != "english" {
		t.Fatalf("unexpected locales: %v", seenLocales)
	}
	for _, ua := range seenAgents {
		if !strings.Contains(ua, "Mozilla/5.0") {
			t.Fatalf("missing browser User-Agent: %q", ua)
		}
	}
}

func TestDocumentClientFetchStatusErrorsAndLimits(t *testing.T) {
	t.Run("non-200 status error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		targetURL, _ := url.Parse(srv.URL)
		client := documentClient{&http.Client{Transport: rewriteToServerTransport{target: targetURL, base: srv.Client().Transport}}}
		if _, err := client.Fetch(context.Background(), "en"); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
			t.Fatalf("expected HTTP 503 error, got %v", err)
		}
	})

	t.Run("oversized body rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("a"), maxSourceBytes+1))
		}))
		defer srv.Close()
		targetURL, _ := url.Parse(srv.URL)
		client := documentClient{&http.Client{Transport: rewriteToServerTransport{target: targetURL, base: srv.Client().Transport}}}
		if _, err := client.Fetch(context.Background(), "zh"); err == nil || !strings.Contains(err.Error(), "响应过大") {
			t.Fatalf("expected oversized response error, got %v", err)
		}
	})

	t.Run("cancelled context returns ctx error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer srv.Close()
		targetURL, _ := url.Parse(srv.URL)
		client := documentClient{&http.Client{Transport: rewriteToServerTransport{target: targetURL, base: srv.Client().Transport}}}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := client.Fetch(ctx, "en"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("transport failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		targetURL, _ := url.Parse(srv.URL)
		base := srv.Client().Transport
		srv.Close()
		client := documentClient{&http.Client{Transport: rewriteToServerTransport{target: targetURL, base: base}}}
		if _, err := client.Fetch(context.Background(), "en"); err == nil || !strings.Contains(err.Error(), "网络请求失败") {
			t.Fatalf("expected network failure error, got %v", err)
		}
	})
}

func TestSourceClientRedirectPolicyAndTLSDial(t *testing.T) {
	sc := sourceClient()
	if sc.Client == nil || sc.Timeout != 15*time.Second || sc.CheckRedirect == nil {
		t.Fatalf("unexpected sourceClient configuration: %+v", sc.Client)
	}

	sameHostReq, _ := http.NewRequest(http.MethodGet, "https://"+sourceHost+"/doc/marketing/upcoming_events?l=english", nil)
	if err := sc.CheckRedirect(sameHostReq, []*http.Request{sameHostReq}); err != nil {
		t.Fatalf("expected same-host HTTPS redirect allowed, got %v", err)
	}
	tooMany := make([]*http.Request, 10)
	for _, badURL := range []string{
		"http://" + sourceHost + "/doc",
		"https://evil.example/doc",
		"https://user@" + sourceHost + "/doc",
	} {
		req, _ := http.NewRequest(http.MethodGet, badURL, nil)
		if err := sc.CheckRedirect(req, []*http.Request{sameHostReq}); !errors.Is(err, http.ErrUseLastResponse) {
			t.Fatalf("CheckRedirect(%s) = %v, want ErrUseLastResponse", badURL, err)
		}
	}
	if err := sc.CheckRedirect(sameHostReq, tooMany); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected >=10 redirects blocked, got %v", err)
	}

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("l") == "schinese" {
			_, _ = w.Write([]byte("<h2>秋季特卖 | 2026 年 11 月 5 日 - 12 日</h2>"))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer tlsSrv.Close()

	tr := sc.Transport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, tlsSrv.Listener.Addr().String())
	}
	wireClient := documentClient{&http.Client{
		Transport:     tr,
		Timeout:       sc.Timeout,
		CheckRedirect: sc.CheckRedirect,
	}}
	got, err := wireClient.Fetch(context.Background(), "zh")
	if err != nil || !strings.Contains(got, "秋季特卖") {
		t.Fatalf("TLS wire Fetch(zh) = (%q, %v)", got, err)
	}
}
