package httpx

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestOneShotHTTPProxyCloseDoesNotDrainStalledBody(t *testing.T) {
	for _, mode := range []string{"early close", "canceled", "deadline exceeded"} {
		t.Run(mode, func(t *testing.T) {
			clientConn, serverConn := net.Pipe()
			defer serverConn.Close() // Unblocks the old implementation on test failure.
			dialer := &recordingDialer{dial: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
			go func() {
				buf := make([]byte, 4096)
				_, _ = serverConn.Read(buf)
				// Advertise more bytes without writing any or closing the socket.
				_, _ = fmt.Fprint(serverConn, "HTTP/1.1 200 OK\r\nContent-Length: 200\r\n\r\n")
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "deadline exceeded" {
				var stopDeadline context.CancelFunc
				ctx, stopDeadline = context.WithTimeout(ctx, 250*time.Millisecond)
				defer stopDeadline()
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://192.0.2.1/", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := roundTripViaHTTPProxy(ctx, dialer, &url.URL{Scheme: "http", Host: "proxy.test:3128"}, req, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "canceled" {
				cancel()
			} else if mode == "deadline exceeded" {
				read := make(chan error, 1)
				go func() { _, err := resp.Body.Read(make([]byte, 1)); read <- err }()
				select {
				case err := <-read:
					if err == nil || ctx.Err() != context.DeadlineExceeded {
						t.Fatalf("stalled read did not unblock at deadline: %v (context: %v)", err, ctx.Err())
					}
				case <-time.After(time.Second):
					t.Fatal("deadline left the proxy read blocked")
				}
			}
			done := make(chan struct{})
			go func() { defer close(done); _ = resp.Body.Close() }()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("closing the one-shot connection waited for a stalled response body")
			}
		})
	}
}
