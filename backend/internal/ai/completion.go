package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bytedance/rss-pal/internal/config"
)

// Keep error classification through errors.Is/As while making the printable
// error safe for summary logs and client frames, even if a provider echoes auth.
type redactedStreamError struct {
	err     error
	message string
}

func (e *redactedStreamError) Error() string { return e.message }
func (e *redactedStreamError) Unwrap() error { return e.err }

func (s *Summarizer) redactStreamError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	// The selected article client owns the actual routed credentials. Redact
	// here, before its error is handed back to the shared service/API client.
	secrets := append([]string{s.baseURL, s.apiKey}, config.SplitAPIKeys(s.apiKey)...)
	if s.resilience != nil && s.resilience.config.Enabled() {
		c := s.resilience.config
		secrets = append(secrets, c.BaseURL, c.APIKey)
		secrets = append(secrets, config.SplitAPIKeys(c.APIKey)...)
	}
	if s.adaption != nil {
		c := s.adaption.cfg
		secrets = append(secrets, c.BaseURL, c.APIKey)
		secrets = append(secrets, config.SplitAPIKeys(c.APIKey)...)
	}
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	if message == err.Error() {
		return err
	}
	return &redactedStreamError{err: err, message: message}
}

// Text and vision share the same retry boundary: only length before any
// non-empty content delta is safe to repeat, and only once. Each attempt returns
// after closing its body (and admission lease), before the next admission.
func (s *Summarizer) doCallStream(ctx context.Context, req chatStreamRequest, onDelta func(string), errorPrefix string) (result string, err error) {
	defer func() { err = s.redactStreamError(err) }()
	emitted := false
	trackDelta := func(delta string) {
		if delta != "" {
			emitted = true
		}
		onDelta(delta)
	}
	result, err = s.doCallStreamOnce(ctx, req, trackDelta, errorPrefix)
	var incomplete *completionError
	if emitted || !errors.As(err, &incomplete) || incomplete.reason != "length" || req.MaxTokens >= 16000 {
		return result, err
	}
	req.MaxTokens = min(req.MaxTokens*2, 16000)
	return s.doCallStreamOnce(ctx, req, trackDelta, errorPrefix)
}

func (s *Summarizer) doCallStreamOnce(ctx context.Context, req chatStreamRequest, onDelta func(string), errorPrefix string) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, "POST", s.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+s.apiKey)
	httpReq.Header.Set("Accept", "text/event-stream")
	resp, err := s.doAdmitted(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("%s %d: %s", errorPrefix, resp.StatusCode, string(respBody))
	}
	result, err := readCompletionStream(resp.Body, onDelta)
	if err == nil {
		s.recordSummaryRequest(body)
	}
	return result, err
}

// completionError is terminal for the ordinary transport retry loop. Only a
// token-limit finish is eligible for one separate request with more headroom.
type completionError struct{ reason string }

func (e *completionError) Error() string {
	return fmt.Sprintf("AI 输出未完成（%s），请重试生成总结", e.reason)
}
func (e *completionError) ContentFiltered() bool { return e.reason == "content_filter" }
func isCompletionError(err error) bool           { var e *completionError; return errors.As(err, &e) }

// IsContentFiltered reports whether an AI call was rejected by the upstream
// provider's content safety / moderation filter (HTTP 400 contentFilter /
// code 1301 or finish_reason="content_filter").
func IsContentFiltered(err error) bool {
	var e *completionError
	return errors.As(err, &e) && e.ContentFiltered()
}
func checkFinishReason(reason string) error {
	// Empty is supported for older OpenAI-compatible providers that omit it.
	if reason == "" || reason == "stop" {
		return nil
	}
	return &completionError{reason: reason}
}

// doCall retries a token-limited nonstream response once from scratch. Nothing
// from the incomplete attempt is returned or persisted. Each HTTP body closes
// before the next admission, so concurrency leases are never held over retries.
func (s *Summarizer) doCall(ctx context.Context, body []byte, maxTokens int) (result string, err error) {
	defer func() { err = s.redactStreamError(err) }()
	result, err = s.doCallOnce(ctx, body, maxTokens)
	var incomplete *completionError
	if !errors.As(err, &incomplete) || incomplete.reason != "length" || maxTokens >= 16000 {
		return result, err
	}
	var req chatRequest
	if decodeErr := json.Unmarshal(body, &req); decodeErr != nil {
		return "", decodeErr
	}
	req.MaxTokens = min(maxTokens*2, 16000)
	retryBody, marshalErr := json.Marshal(req)
	if marshalErr != nil {
		return "", marshalErr
	}
	return s.doCallOnce(ctx, retryBody, req.MaxTokens)
}

// A terminal event is required even if the underlying HTTP connection closes
// cleanly. Already emitted deltas are previews; an error prevents persistence.
func readCompletionStream(body io.Reader, onDelta func(string)) (string, error) {
	var full strings.Builder
	reader := bufio.NewReader(body)
	finished := false
	var finishErr error
	for {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return full.String(), err
		}
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "[DONE]" {
				finished = true
				break
			}
			var chunk streamChunk
			if json.Unmarshal([]byte(payload), &chunk) != nil {
				return full.String(), &completionError{reason: "invalid_stream"}
			}
			for _, ch := range chunk.Choices {
				if ch.Delta.Content != "" {
					full.WriteString(ch.Delta.Content)
					onDelta(ch.Delta.Content)
				}
				if ch.FinishReason != "" {
					finished = true
					if e := checkFinishReason(ch.FinishReason); e != nil {
						finishErr = e
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
	}
	if finishErr != nil {
		return full.String(), finishErr
	}
	if !finished {
		return full.String(), &completionError{reason: "interrupted_stream"}
	}
	if strings.TrimSpace(full.String()) == "" {
		return "", &completionError{reason: "empty_output"}
	}
	return full.String(), nil
}
