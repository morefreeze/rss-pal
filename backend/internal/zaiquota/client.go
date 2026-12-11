package zaiquota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	quotaLimitPath = "/api/monitor/usage/quota/limit"
	maxBodyBytes   = 1 << 20 // 1 MiB
)

// flexInt64 accepts both JSON integers and floating-point numbers (e.g. 100 or 100.0).
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	var i int64
	if err := json.Unmarshal(data, &i); err == nil {
		*f = flexInt64(i)
		return nil
	}
	var fl float64
	if err := json.Unmarshal(data, &fl); err != nil {
		return err
	}
	*f = flexInt64(math.Round(fl))
	return nil
}

func (f *flexInt64) ptr() *int64 {
	if f == nil {
		return nil
	}
	v := int64(*f)
	return &v
}

type rawQuotaResponse struct {
	Code    int           `json:"code"`
	Msg     string        `json:"msg"`
	Success *bool         `json:"success"`
	Data    *rawQuotaData `json:"data"`
}

type rawQuotaData struct {
	Level       string          `json:"level"`
	PlanName    string          `json:"planName"`
	Plan        string          `json:"plan"`
	PlanType    string          `json:"plan_type"`
	PackageName string          `json:"packageName"`
	Limits      []rawQuotaLimit `json:"limits"`
}

type rawQuotaLimit struct {
	Type          string            `json:"type"`
	Unit          int               `json:"unit"`
	Number        int               `json:"number"`
	Percentage    *float64          `json:"percentage"`
	Usage         *flexInt64        `json:"usage"`
	CurrentValue  *flexInt64        `json:"currentValue"`
	Remaining     *flexInt64        `json:"remaining"`
	NextResetTime *flexInt64        `json:"nextResetTime"`
	UsageDetails  []rawUsageDetails `json:"usageDetails"`
}

type rawUsageDetails struct {
	ModelCode string    `json:"modelCode"`
	Usage     flexInt64 `json:"usage"`
}

// Client queries Z.AI / BigModel monitor quota endpoints.
type Client struct {
	httpClient *http.Client
	now        func() time.Time
}

// NewClient creates a quota HTTP client with a 10s timeout and redirects
// disabled so credentials cannot be forwarded to another host.
func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultRequestTimeout}
	}
	cloned := *httpClient
	if cloned.Timeout <= 0 {
		cloned.Timeout = DefaultRequestTimeout
	}
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		httpClient: &cloned,
		now:        time.Now,
	}
}

// Fetch queries <origin>/api/monitor/usage/quota/limit for a single discovered
// key and returns a populated KeyQuota. Network, HTTP, and schema failures are
// encoded in KeyQuota.Status / KeyQuota.Error rather than failing the batch.
func (c *Client) Fetch(ctx context.Context, dk discoveredKey) KeyQuota {
	out := KeyQuota{
		ID:            dk.ID,
		MaskedKey:     dk.MaskedKey,
		Origin:        dk.Origin,
		EndpointLabel: dk.EndpointLabel,
		Sources:       append([]string(nil), dk.Sources...),
	}
	if dk.Origin != OriginGlobal && dk.Origin != OriginChina {
		out.Status = StatusError
		out.Error = "不支持的 Z.AI 接口地址"
		return out
	}

	reqCtx, cancel := context.WithTimeout(ctx, DefaultRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, dk.Origin+quotaLimitPath, nil)
	if err != nil {
		out.Status = StatusError
		out.Error = "构造 Z.AI 配额请求失败"
		return out
	}
	req.Header.Set("Authorization", "Bearer "+dk.RawKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		out.Status = StatusError
		if isTimeoutErr(err) {
			out.Error = "请求 Z.AI 配额接口超时"
		} else {
			out.Error = "连接 Z.AI 配额接口失败，请稍后重试"
		}
		return out
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if readErr != nil || len(body) > maxBodyBytes {
		out.Status = StatusError
		out.Error = "读取 Z.AI 配额响应失败"
		return out
	}

	return ParseQuotaResponse(out, resp.StatusCode, body, dk.RawKey, c.now())
}

// ParseQuotaResponse defensively parses an upstream Z.AI quota HTTP response
// into a KeyQuota record.
func ParseQuotaResponse(base KeyQuota, statusCode int, body []byte, rawKey string, now time.Time) KeyQuota {
	var parsed rawQuotaResponse
	unmarshalErr := json.Unmarshal(body, &parsed)

	if statusCode != http.StatusOK {
		if unmarshalErr == nil && isNoCodingPlanMsg(parsed.Msg) {
			base.Status = StatusNoCodingPlan
			base.Error = ""
			return base
		}
		base.Status = StatusError
		base.Error = fmt.Sprintf("Z.AI 配额接口返回 HTTP %d", statusCode)
		return base
	}

	if unmarshalErr != nil {
		base.Status = StatusError
		base.Error = "Z.AI 配额接口响应格式无效"
		return base
	}

	if (parsed.Success != nil && !*parsed.Success) || (parsed.Code != 0 && parsed.Code != http.StatusOK) {
		if isNoCodingPlanMsg(parsed.Msg) {
			base.Status = StatusNoCodingPlan
			base.Error = ""
			return base
		}
		base.Status = StatusError
		msg := sanitizeErrorMessage(parsed.Msg, rawKey)
		if msg == "" {
			if parsed.Code != 0 {
				msg = fmt.Sprintf("Z.AI 配额接口返回错误 (code %d)", parsed.Code)
			} else {
				msg = "Z.AI 配额接口返回失败"
			}
		}
		base.Error = msg
		return base
	}

	if parsed.Data == nil {
		base.Status = StatusUnavailable
		base.Error = ""
		return base
	}

	base.PlanLevel = firstNonEmpty(
		parsed.Data.Level,
		parsed.Data.PlanName,
		parsed.Data.Plan,
		parsed.Data.PlanType,
		parsed.Data.PackageName,
	)

	if len(parsed.Data.Limits) == 0 {
		base.Status = StatusUnavailable
		base.Error = ""
		return base
	}

	fiveHourMaxReset := now.Add(5*time.Hour + time.Minute)

	for _, lim := range parsed.Data.Limits {
		typ := strings.ToUpper(strings.TrimSpace(lim.Type))
		pct := parsePercentage(lim.Percentage)

		switch {
		case (typ == "TOKENS_LIMIT" || typ == "CREDIT_LIMIT") && lim.Unit == 6 && lim.Number == 1:
			base.Weekly = &QuotaWindow{
				Percentage:   pct,
				Usage:        lim.Usage.ptr(),
				CurrentValue: lim.CurrentValue.ptr(),
				Remaining:    lim.Remaining.ptr(),
				NextResetAt:  formatResetTime(lim.NextResetTime, time.Time{}),
			}

		case (typ == "TOKENS_LIMIT" || typ == "CREDIT_LIMIT") && lim.Unit == 3 && lim.Number == 5:
			base.FiveHour = &QuotaWindow{
				Percentage:   pct,
				Usage:        lim.Usage.ptr(),
				CurrentValue: lim.CurrentValue.ptr(),
				Remaining:    lim.Remaining.ptr(),
				NextResetAt:  formatResetTime(lim.NextResetTime, fiveHourMaxReset),
			}

		case typ == "TIME_LIMIT" && lim.Unit == 5 && lim.Number == 1:
			mcp := &MCPQuota{
				Percentage:   pct,
				Usage:        lim.Usage.ptr(),
				CurrentValue: lim.CurrentValue.ptr(),
				Remaining:    lim.Remaining.ptr(),
				NextResetAt:  formatResetTime(lim.NextResetTime, time.Time{}),
			}
			for _, d := range lim.UsageDetails {
				code := strings.TrimSpace(d.ModelCode)
				if code == "" {
					continue
				}
				mcp.Details = append(mcp.Details, MCPUsageDetail{
					ModelCode: code,
					Usage:     int64(d.Usage),
				})
			}
			base.MCPMonthly = mcp
		}
	}

	if base.Weekly == nil && base.FiveHour == nil && base.MCPMonthly == nil {
		base.Status = StatusUnavailable
		base.Error = ""
		return base
	}

	base.Status = StatusOK
	base.Error = ""
	return base
}

func parsePercentage(p *float64) int {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return 0
	}
	v := int(math.Round(*p))
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func formatResetTime(ms *flexInt64, maxAllowed time.Time) string {
	if ms == nil || int64(*ms) <= 0 {
		return ""
	}
	t := time.UnixMilli(int64(*ms)).UTC()
	if !maxAllowed.IsZero() && t.After(maxAllowed) {
		return ""
	}
	return t.Format(time.RFC3339)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func isNoCodingPlanMsg(msg string) bool {
	return strings.Contains(strings.ToLower(msg), "coding plan")
}

func sanitizeErrorMessage(msg, rawKey string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	if rawKey != "" {
		msg = strings.ReplaceAll(msg, rawKey, "***")
	}
	var b strings.Builder
	count := 0
	for _, r := range msg {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		} else if r < 32 {
			continue
		}
		if count >= 200 {
			b.WriteString("...")
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func isTimeoutErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
