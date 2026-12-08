package ai

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const anthropicPartialStream = "data: {\"type\":\"message_start\",\"message\":{\"model\":\"claude\"}}\n\n" +
	"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n"

func TestAnthropicScannerErrorClassificationIsRedacted(t *testing.T) {
	for _, tc := range []struct {
		name              string
		cause             error
		network, canceled bool
	}{
		{"timeout", &net.DNSError{Err: "secret-api-key", IsTimeout: true}, true, false},
		{"disconnect", fmt.Errorf("secret-api-key: %w", io.ErrUnexpectedEOF), true, false},
		{"cancel", fmt.Errorf("secret-api-key: %w", context.Canceled), false, true},
		{"invalid stream", errors.New("secret-api-key invalid content"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := io.NopCloser(io.MultiReader(strings.NewReader(anthropicPartialStream), anthropicFailingBody{err: tc.cause}))
			stream := &anthropicStream{source: source, scanner: bufio.NewScanner(source)}
			defer stream.Close()
			_, err := io.ReadAll(stream)
			if err == nil || strings.Contains(err.Error(), "secret-api-key") {
				t.Fatalf("unsafe read error: %v", err)
			}
			if networkFailure(err) != tc.network || errors.Is(err, context.Canceled) != tc.canceled {
				t.Fatalf("incorrect redacted classification: %v", err)
			}
		})
	}
}

func TestAnthropicStreamReadFailuresCoolKeysAndReopenCircuit(t *testing.T) {
	for _, failure := range []string{"disconnect", "timeout", "premature EOF"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if failure == "disconnect" {
					w.Header().Set("Content-Length", "100000")
				}
				fmt.Fprint(w, anthropicPartialStream)
				w.(http.Flusher).Flush()
				if failure == "timeout" {
					<-r.Context().Done()
				}
			}))
			defer server.Close()
			s := NewSummarizer("secret-a,secret-b", server.URL)
			s.providerProtocol = "anthropic"
			s.httpClient.Timeout = time.Second
			s.resilience.config.FailureThreshold = 2
			now := fakeClock(s)
			p := s.resilience.state(s)
			readFailure := func() {
				t.Helper()
				var deltas strings.Builder
				result, err := s.callStream(context.Background(), "prompt", 100, func(d string) { deltas.WriteString(d) })
				if result != "partial" || deltas.String() != "partial" || err == nil || !networkFailure(err) {
					t.Fatalf("result=%q deltas=%q classified=%v err=%v", result, deltas.String(), networkFailure(err), err)
				}
				if strings.Contains(err.Error(), "secret-") {
					t.Fatal("credential leaked")
				}
			}
			readFailure()
			p.mu.Lock()
			firstCooled := p.cooling[0].After(s.resilience.now()) && p.cooling[1].IsZero()
			failures := p.failures
			p.mu.Unlock()
			if !firstCooled || failures != 1 {
				t.Fatalf("first read failure: cooled=%v failures=%d", firstCooled, failures)
			}
			readFailure()
			if calls.Load() != 2 {
				t.Fatalf("stream unexpectedly replayed: calls=%d", calls.Load())
			}
			if _, err := s.callStream(context.Background(), "prompt", 100, func(string) {}); !errors.Is(err, errCircuitOpen) {
				t.Fatalf("read failures did not open circuit: %v", err)
			}
			now.Add(int64(time.Minute))
			readFailure() // a failed half-open probe must reopen immediately
			p.mu.Lock()
			reopened := p.openUntil.After(s.resilience.now()) && !p.probing && p.epoch == 2
			p.mu.Unlock()
			if !reopened {
				t.Fatal("failed half-open stream did not reopen circuit")
			}
			if _, err := s.callStream(context.Background(), "prompt", 100, func(string) {}); !errors.Is(err, errCircuitOpen) {
				t.Fatalf("probe failure did not suppress requests: %v", err)
			}
			if calls.Load() != 3 {
				t.Fatalf("unexpected upstream calls=%d", calls.Load())
			}
		})
	}
}

func TestAnthropicStreamCallerCancellationDoesNotCountAsFailure(t *testing.T) {
	for _, halfOpen := range []bool{false, true} {
		t.Run(fmt.Sprintf("half_open=%t", halfOpen), func(t *testing.T) {
			var calls atomic.Int32
			var healthy atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if halfOpen && n == 1 {
					w.Header().Set("Content-Length", "100000")
				}
				fmt.Fprint(w, anthropicPartialStream)
				w.(http.Flusher).Flush()
				if halfOpen && n == 1 {
					return
				}
				if healthy.Load() {
					fmt.Fprint(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
					return
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			s := NewSummarizer("secret-a,secret-b", server.URL)
			s.providerProtocol = "anthropic"
			s.resilience.config.FailureThreshold = 1
			now := fakeClock(s)
			p := s.resilience.state(s)
			if halfOpen {
				if _, err := s.callStream(context.Background(), "prompt", 100, func(string) {}); err == nil {
					t.Fatal("expected setup disconnect")
				}
				p.mu.Lock()
				opened := p.openUntil.After(s.resilience.now())
				p.mu.Unlock()
				if !opened {
					t.Fatal("setup disconnect did not open circuit")
				}
				now.Add(int64(time.Minute))
			}
			p.mu.Lock()
			priorFailures, priorEpoch, priorOpen := p.failures, p.epoch, p.openUntil
			priorCooling := append([]time.Time(nil), p.cooling...)
			p.mu.Unlock()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			out, err := s.callStream(ctx, "prompt", 100, func(string) { cancel() })
			if out != "partial" || !errors.Is(err, context.Canceled) || networkFailure(err) {
				t.Fatalf("caller cancellation lost classification: out=%q err=%v", out, err)
			}
			p.mu.Lock()
			unchanged := p.failures == priorFailures && p.epoch == priorEpoch && p.openUntil.Equal(priorOpen) && !p.probing
			for i := range p.cooling {
				unchanged = unchanged && p.cooling[i].Equal(priorCooling[i])
			}
			p.mu.Unlock()
			if !unchanged {
				t.Fatal("caller cancellation changed cooldown/failures or retained probe permit")
			}
			healthy.Store(true)
			if _, err := s.callStream(context.Background(), "prompt", 100, func(string) {}); err != nil {
				t.Fatalf("cancelled probe blocked recovery: %v", err)
			}
		})
	}
}
