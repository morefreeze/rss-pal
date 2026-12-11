package httpx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestProxyFallbackResolverReplacesSyntheticDNSAnswer(t *testing.T) {
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("198.18.0.127")}}, nil
	}}
	trusted := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("185.199.108.133")}}, nil
	}}

	got, err := (proxyFallbackResolver{system: system, trusted: trusted}).LookupIPAddr(t.Context(), "raw.githubusercontent.com")
	if err != nil {
		t.Fatalf("LookupIPAddr: %v", err)
	}
	if len(got) != 1 || !got[0].IP.Equal(net.ParseIP("185.199.108.133")) {
		t.Fatalf("resolved addresses = %v, want trusted public address", got)
	}
}

func TestProxyFallbackClientPinsTrustedAddress(t *testing.T) {
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("198.18.0.127")}}, nil
	}}
	trusted := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("185.199.108.133")}}, nil
	}}
	proxyURL, err := url.Parse("http://127.0.0.1:8888")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 1)
	proxyDialer := &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			var raw strings.Builder
			for {
				line, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				raw.WriteString(line)
				if line == "\r\n" {
					requests <- raw.String()
					break
				}
			}
			_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}()
		return client, nil
	}}
	client := newClientWithProxyFallback(time.Second, system, trusted, proxyDialer, func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	})

	response, err := client.Get("http://raw.githubusercontent.com/feed")
	if err != nil {
		t.Fatalf("proxied request failed: %v", err)
	}
	response.Body.Close()
	if request := <-requests; !strings.Contains(request, "GET http://185.199.108.133:80/feed HTTP/1.1\r\n") {
		t.Fatalf("proxy request did not use trusted address: %q", request)
	}
}

func TestDoHResolverReturnsPublicAAnswers(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests++
		if got := request.URL.Query().Get("name"); got != "raw.githubusercontent.com" {
			t.Fatalf("DoH name = %q", got)
		}
		w.Header().Set("Content-Type", "application/dns-json")
		fmt.Fprint(w, `{"Status":0,"Answer":[{"name":"raw.githubusercontent.com","type":5,"data":"example.invalid"},{"name":"raw.githubusercontent.com","type":1,"data":"185.199.108.133"}]}`)
	}))
	defer server.Close()

	resolver := &dohResolver{endpoint: server.URL, client: server.Client()}
	got, err := resolver.LookupIPAddr(t.Context(), "raw.githubusercontent.com")
	if err != nil {
		t.Fatalf("LookupIPAddr: %v", err)
	}
	if len(got) != 1 || !got[0].IP.Equal(net.ParseIP("185.199.108.133")) {
		t.Fatalf("resolved addresses = %v, want public A answer", got)
	}
	if _, err := resolver.LookupIPAddr(t.Context(), "raw.githubusercontent.com"); err != nil {
		t.Fatalf("cached LookupIPAddr: %v", err)
	}
	if requests != 1 {
		t.Fatalf("DoH requests = %d, want one cached lookup", requests)
	}
}

func TestDoHResolverBoundsSuccessfulHostCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":1,"data":"185.199.108.133"}]}`)
	}))
	defer server.Close()

	resolver := &dohResolver{endpoint: server.URL, client: server.Client()}
	const expectedCapacity = 256
	for index := 0; index <= expectedCapacity; index++ {
		host := fmt.Sprintf("host-%03d.example", index)
		if _, err := resolver.LookupIPAddr(t.Context(), host); err != nil {
			t.Fatalf("LookupIPAddr(%q): %v", host, err)
		}
	}
	if got := len(resolver.cache); got > expectedCapacity {
		t.Fatalf("DoH cache entries = %d, want at most %d", got, expectedCapacity)
	}
}

func TestSyntheticDNSLiteralIsNeverAnOutboundTarget(t *testing.T) {
	const rawURL = "http://198.18.0.127/feed"
	if _, err := ValidateURL(rawURL); err == nil {
		t.Fatal("ValidateURL accepted a synthetic DNS literal")
	}

	request, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pinRequest(request, net.DefaultResolver); err == nil {
		t.Fatal("pinRequest accepted a synthetic DNS literal")
	}

	dialed := false
	dial := safeDialContext(net.DefaultResolver, &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, errors.New("unexpected dial")
	}})
	if _, err := dial(t.Context(), "tcp", "198.18.0.127:80"); err == nil {
		t.Fatal("safeDialContext accepted a synthetic DNS literal")
	}
	if dialed {
		t.Fatal("synthetic DNS literal reached the network dialer")
	}
}

func TestProxiedClientPrefersTrustedResolverOverPoisonedSystemDNS(t *testing.T) {
	systemCalls := 0
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		systemCalls++
		return []net.IPAddr{{IP: net.ParseIP("128.242.245.43")}}, nil
	}}
	trusted := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("172.67.70.54")}}, nil
	}}
	proxyURL, err := url.Parse("http://127.0.0.1:8888")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 2)
	proxyDialer := &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			var raw strings.Builder
			for {
				line, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				raw.WriteString(line)
				if line == "\r\n" {
					requests <- raw.String()
					break
				}
			}
			_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}()
		return client, nil
	}}

	client := newClientWithProxyFallback(time.Second, system, trusted, proxyDialer, func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	})
	resp, err := client.Get("http://r.jina.ai/article")
	if err != nil {
		t.Fatalf("proxied NewClient request failed: %v", err)
	}
	resp.Body.Close()
	if got := <-requests; !strings.Contains(got, "GET http://172.67.70.54:80/article HTTP/1.1\r\n") {
		t.Fatalf("proxied NewClient pinned wrong address: %q", got)
	}
	if systemCalls != 0 {
		t.Fatalf("proxied request queried system DNS %d times, want 0", systemCalls)
	}

	buffered := withBufferedGETAddressFallback(newClientWithProxyFallback(time.Second, system, trusted, proxyDialer, func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	}))
	resp, err = buffered.Get("http://r.jina.ai/buffered")
	if err != nil {
		t.Fatalf("proxied buffered GET failed: %v", err)
	}
	resp.Body.Close()
	if got := <-requests; !strings.Contains(got, "GET http://172.67.70.54:80/buffered HTTP/1.1\r\n") {
		t.Fatalf("proxied buffered GET pinned wrong address: %q", got)
	}
	if systemCalls != 0 {
		t.Fatalf("proxied buffered GET queried system DNS %d times, want 0", systemCalls)
	}
}

func TestProxiedClientDoesNotFallbackToSystemOnUnsafeDoHAddress(t *testing.T) {
	dohServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":1,"data":"127.0.0.1"}]}`)
	}))
	defer dohServer.Close()

	systemCalls := 0
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		systemCalls++
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}}
	trusted := &dohResolver{endpoint: dohServer.URL, client: dohServer.Client()}
	proxyURL, err := url.Parse("http://127.0.0.1:8888")
	if err != nil {
		t.Fatal(err)
	}
	client := newClientWithProxyFallback(time.Second, system, trusted, &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("unsafe DoH answer reached dialer")
		return nil, errors.New("unexpected dial")
	}}, func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	})

	if _, err := client.Get("http://internal.attacker.test/"); err == nil {
		t.Fatal("expected unsafe DoH address to fail")
	}
	if systemCalls != 0 {
		t.Fatalf("unsafe DoH answer fell back to system DNS (%d calls)", systemCalls)
	}
}

func TestProxiedRedirectUsesTrustedResolver(t *testing.T) {
	systemCalls := 0
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		systemCalls++
		return []net.IPAddr{{IP: net.ParseIP("128.242.245.43")}}, nil
	}}
	trusted := fakeResolver{lookup: func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host == "origin.example" {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		if host == "dest.example" {
			return []net.IPAddr{{IP: net.ParseIP("172.67.70.54")}}, nil
		}
		return nil, fmt.Errorf("unexpected host %q", host)
	}}
	proxyURL, err := url.Parse("http://127.0.0.1:8888")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 2)
	proxyDialer := &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			var raw strings.Builder
			for {
				line, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				raw.WriteString(line)
				if line == "\r\n" {
					break
				}
			}
			reqText := raw.String()
			requests <- reqText
			if strings.Contains(reqText, "93.184.216.34") {
				_, _ = io.WriteString(server, "HTTP/1.1 302 Found\r\nLocation: http://dest.example/final\r\nContent-Length: 0\r\n\r\n")
				return
			}
			_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}()
		return client, nil
	}}

	client := newClientWithProxyFallback(time.Second, system, trusted, proxyDialer, func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	})
	resp, err := client.Get("http://origin.example/start")
	if err != nil {
		t.Fatalf("proxied redirect failed: %v", err)
	}
	resp.Body.Close()
	first := <-requests
	second := <-requests
	if !strings.Contains(first, "GET http://93.184.216.34:80/start HTTP/1.1\r\n") {
		t.Fatalf("first request pinned wrong address: %q", first)
	}
	if !strings.Contains(second, "GET http://172.67.70.54:80/final HTTP/1.1\r\n") {
		t.Fatalf("redirect request pinned wrong address: %q", second)
	}
	if systemCalls != 0 {
		t.Fatalf("proxied redirect queried system DNS %d times, want 0", systemCalls)
	}
}

func TestProxiedClientFallsBackToSystemOnTransientDoHError(t *testing.T) {
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}}
	trusted := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return nil, errors.New("DoH lookup: timeout")
	}}
	proxyURL, err := url.Parse("http://127.0.0.1:8888")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 1)
	proxyDialer := &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			var raw strings.Builder
			for {
				line, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				raw.WriteString(line)
				if line == "\r\n" {
					requests <- raw.String()
					break
				}
			}
			_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}()
		return client, nil
	}}

	client := newClientWithProxyFallback(time.Second, system, trusted, proxyDialer, func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	})
	resp, err := client.Get("http://fallback.example/feed")
	if err != nil {
		t.Fatalf("expected fallback to system DNS: %v", err)
	}
	resp.Body.Close()
	if got := <-requests; !strings.Contains(got, "GET http://93.184.216.34:80/feed HTTP/1.1\r\n") {
		t.Fatalf("fallback pinned wrong address: %q", got)
	}
}

func TestDirectRequestWithNoProxyStillUsesSystemDNSFirst(t *testing.T) {
	trustedCalls := 0
	system := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}}
	trusted := fakeResolver{lookup: func(context.Context, string) ([]net.IPAddr, error) {
		trustedCalls++
		return []net.IPAddr{{IP: net.ParseIP("172.67.70.54")}}, nil
	}}
	dialedAddr := ""
	directDialer := &recordingDialer{dial: func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialedAddr = addr
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			for {
				line, readErr := reader.ReadString('\n')
				if readErr != nil || line == "\r\n" {
					break
				}
			}
			_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}()
		return client, nil
	}}

	client := newClientWithProxyFallback(time.Second, system, trusted, directDialer, func(*http.Request) (*url.URL, error) {
		return nil, nil
	})
	resp, err := client.Get("http://direct.example/feed")
	if err != nil {
		t.Fatalf("direct request failed: %v", err)
	}
	resp.Body.Close()
	if dialedAddr != "93.184.216.34:80" {
		t.Fatalf("direct dialed %q, want 93.184.216.34:80", dialedAddr)
	}
	if trustedCalls != 0 {
		t.Fatalf("direct request queried DoH %d times, want 0", trustedCalls)
	}
}
