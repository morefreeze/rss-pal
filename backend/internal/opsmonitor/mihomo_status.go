package opsmonitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	defaultMihomoGuardStateFile = "/var/lib/mihomo-guard/state.json"
	mihomoStateMaxBytes         = 1 << 20
	mihomoHeartbeatStaleAfter   = 30 * time.Second
	feishuActionMihomoRefresh   = "mihomo_refresh"

	defaultMihomoHourlyLimit  = int64(500) * 1024 * 1024
	defaultMihomoDailyLimit   = int64(1) * 1024 * 1024 * 1024
	defaultMihomoMonthlyLimit = int64(20) * 1024 * 1024 * 1024
)

var (
	mihomoWindowLabels = map[string]string{
		"hourly":  "每小时",
		"daily":   "每日",
		"monthly": "每月",
	}
	feishuMentionTagRe = regexp.MustCompile(`@_user_\d+`)
)

// MihomoWindowState mirrors one quota window from mihomo_traffic_guard.py state.json.
type MihomoWindowState struct {
	Key     string `json:"key"`
	Bytes   int64  `json:"bytes"`
	ResetAt string `json:"reset_at"`
}

// MihomoGuardState mirrors the sanitized JSON snapshot written by mihomo_traffic_guard.py.
type MihomoGuardState struct {
	Version                  int                          `json:"version"`
	Windows                  map[string]MihomoWindowState `json:"windows"`
	Limits                   map[string]int64             `json:"limits"`
	Degraded                 bool                         `json:"degraded"`
	ExceededWindows          []string                     `json:"exceeded_windows"`
	UnlockAt                 string                       `json:"unlock_at"`
	Timezone                 string                       `json:"timezone"`
	MonthlyResetDay          int                          `json:"monthly_reset_day"`
	NormalMode               string                       `json:"normal_mode"`
	DegradedMode             string                       `json:"degraded_mode"`
	CurrentMode              string                       `json:"current_mode"`
	ActiveProxiedConnections int                          `json:"active_proxied_connections"`
	PollOK                   *bool                        `json:"poll_ok"`
	LastError                string                       `json:"last_error"`
	UpdatedAt                string                       `json:"updated_at"`
}

func loadMihomoLocation(tzName string) *time.Location {
	tzName = strings.TrimSpace(tzName)
	if tzName == "" {
		tzName = "Asia/Shanghai"
	}
	if loc, err := time.LoadLocation(tzName); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// LoadMihomoGuardState reads the sanitized state file written by mihomo_traffic_guard.py.
func LoadMihomoGuardState(path string) (MihomoGuardState, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		path = defaultMihomoGuardStateFile
	}
	f, err := os.Open(path)
	if err != nil {
		return MihomoGuardState{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, mihomoStateMaxBytes))
	if err != nil {
		return MihomoGuardState{}, err
	}
	var st MihomoGuardState
	if err := json.Unmarshal(raw, &st); err != nil {
		return MihomoGuardState{}, err
	}
	if st.Windows == nil {
		st.Windows = map[string]MihomoWindowState{}
	}
	if st.Limits == nil {
		st.Limits = map[string]int64{}
	}
	if st.Limits["hourly"] <= 0 {
		st.Limits["hourly"] = defaultMihomoHourlyLimit
	}
	if st.Limits["daily"] <= 0 {
		st.Limits["daily"] = defaultMihomoDailyLimit
	}
	if st.Limits["monthly"] <= 0 {
		st.Limits["monthly"] = defaultMihomoMonthlyLimit
	}
	if st.MonthlyResetDay <= 0 {
		st.MonthlyResetDay = 25
	}
	if st.Timezone == "" {
		st.Timezone = "Asia/Shanghai"
	}
	if st.NormalMode == "" {
		st.NormalMode = "rule"
	}
	if st.DegradedMode == "" {
		st.DegradedMode = "direct"
	}
	return st, nil
}

func isFeishuMihomoCommand(rawContent string) bool {
	var body struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(rawContent), &body) != nil {
		return false
	}
	cleaned := feishuMentionTagRe.ReplaceAllString(body.Text, " ")
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(cleaned)))
	if len(fields) == 0 {
		return false
	}
	if fields[0] == "/mihomo" {
		return len(fields) == 1 || (len(fields) == 2 && (fields[1] == "status" || fields[1] == "quota"))
	}
	return false
}

func formatMihomoBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	const (
		kib = 1024.0
		mib = 1024.0 * 1024.0
		gib = 1024.0 * 1024.0 * 1024.0
	)
	v := float64(b)
	switch {
	case v >= gib:
		return fmt.Sprintf("%.2f GiB", v/gib)
	case v >= mib:
		return fmt.Sprintf("%.1f MiB", v/mib)
	case v >= kib:
		return fmt.Sprintf("%.1f KiB", v/kib)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatMihomoDurationZH(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d.Round(time.Second) / time.Second)
	days := total / 86400
	rem := total % 86400
	hours := rem / 3600
	rem %= 3600
	mins := rem / 60
	secs := rem % 60
	var b strings.Builder
	if days > 0 {
		fmt.Fprintf(&b, "%d天", days)
	}
	if hours > 0 {
		fmt.Fprintf(&b, "%d小时", hours)
	}
	if mins > 0 {
		fmt.Fprintf(&b, "%d分钟", mins)
	}
	if b.Len() == 0 {
		fmt.Fprintf(&b, "%d秒", secs)
	}
	return b.String()
}

func formatMihomoTimestamp(raw string, loc *time.Location) (string, time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "未知", time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.In(loc).Format("2006-01-02 15:04:05"), ts, true
		}
	}
	return raw, time.Time{}, false
}

// BuildMihomoStatusCard builds a Feishu Card 2.0 payload showing live Mihomo quota & limit status.
func BuildMihomoStatusCard(stateFile string, now time.Time) map[string]any {
	st, err := LoadMihomoGuardState(stateFile)
	if err != nil {
		msg := "⚠️ 无法读取 Mihomo 流量守护状态，请检查 `mihomo-traffic-guard.service` 运行状态。"
		if errors.Is(err, os.ErrNotExist) {
			msg = "⚠️ 未检测到 Mihomo 流量守护状态文件，请确认宿主机 `mihomo-traffic-guard.service` 已启动且只读挂载至容器。"
		}
		return buildMihomoCardEnvelope("orange", []string{
			"**当前状态：** 未就绪 / 读取失败",
			msg,
			fmt.Sprintf("**查询时间：** %s (Asia/Shanghai)", now.In(loadMihomoLocation("Asia/Shanghai")).Format("2006-01-02 15:04:05")),
		})
	}

	loc := loadMihomoLocation(st.Timezone)
	pollOK := st.PollOK == nil || *st.PollOK
	updatedStr, updatedTS, hasUpdated := formatMihomoTimestamp(st.UpdatedAt, loc)
	stale := !hasUpdated || now.Sub(updatedTS) > mihomoHeartbeatStaleAfter

	template := "green"
	statusLine := "✅ 正常运行（未触发限流）"
	if st.Degraded {
		template = "red"
		statusLine = fmt.Sprintf("🚫 已超额降级为 `%s` 模式", strings.ToUpper(st.DegradedMode))
	} else if !pollOK {
		template = "orange"
		statusLine = "⚠️ Mihomo API 轮询异常"
	} else if stale {
		template = "orange"
		statusLine = "⚠️ 守护进程心跳超时（状态可能过期）"
	}

	modeDisplay := strings.ToUpper(strings.TrimSpace(st.CurrentMode))
	if modeDisplay == "" {
		if st.Degraded {
			modeDisplay = strings.ToUpper(st.DegradedMode)
		} else {
			modeDisplay = strings.ToUpper(st.NormalMode)
		}
	}

	lines := []string{
		fmt.Sprintf("**当前状态：** %s", statusLine),
		fmt.Sprintf("**Mihomo 模式：** `%s`　|　**活跃代理连接：** %d", modeDisplay, st.ActiveProxiedConnections),
	}

	if st.Degraded {
		var triggered []string
		for _, w := range st.ExceededWindows {
			if label, ok := mihomoWindowLabels[w]; ok {
				triggered = append(triggered, label)
			}
		}
		if len(triggered) > 0 {
			lines = append(lines, fmt.Sprintf("**触发周期：** %s", strings.Join(triggered, "、")))
		}
		unlockStr, unlockTS, ok := formatMihomoTimestamp(st.UnlockAt, loc)
		if ok {
			rem := unlockTS.Sub(now)
			if rem > 0 {
				lines = append(lines, fmt.Sprintf("**解锁时间：** %s (%s)（约 %s 后自动恢复）", unlockStr, st.Timezone, formatMihomoDurationZH(rem)))
			} else {
				lines = append(lines, fmt.Sprintf("**解锁时间：** %s (%s)（即将自动恢复）", unlockStr, st.Timezone))
			}
		} else if unlockStr != "未知" {
			lines = append(lines, fmt.Sprintf("**解锁时间：** %s", unlockStr))
		}
	}

	if !pollOK && strings.TrimSpace(st.LastError) != "" {
		lines = append(lines, fmt.Sprintf("**最近错误：** `%s`", strings.TrimSpace(st.LastError)))
	}
	if stale && hasUpdated {
		lines = append(lines, fmt.Sprintf("**心跳告警：** 距上次上报已超过 %s，请检查 `mihomo-traffic-guard.service`", formatMihomoDurationZH(now.Sub(updatedTS))))
	}

	lines = append(lines, "", "**三周期代理用量（不含 DIRECT）：**")
	for _, w := range []string{"hourly", "daily", "monthly"} {
		win := st.Windows[w]
		lim := st.Limits[w]
		pct := 0.0
		if lim > 0 {
			pct = float64(win.Bytes) / float64(lim) * 100.0
		}
		label := mihomoWindowLabels[w]
		if w == "monthly" {
			label = fmt.Sprintf("每月（%d日重置）", st.MonthlyResetDay)
		}
		resetStr, _, hasReset := formatMihomoTimestamp(win.ResetAt, loc)
		marker := ""
		if lim > 0 && win.Bytes >= lim {
			marker = " 🚫"
		}
		if hasReset {
			lines = append(lines, fmt.Sprintf("- **%s**：%s / %s（%.1f%%）%s｜重置：`%s`", label, formatMihomoBytes(win.Bytes), formatMihomoBytes(lim), pct, marker, resetStr))
		} else {
			lines = append(lines, fmt.Sprintf("- **%s**：%s / %s（%.1f%%）%s", label, formatMihomoBytes(win.Bytes), formatMihomoBytes(lim), pct, marker))
		}
	}

	lines = append(lines, "", fmt.Sprintf("**状态更新：** `%s` (%s)", updatedStr, st.Timezone))
	return buildMihomoCardEnvelope(template, lines)
}

func buildMihomoCardEnvelope(template string, lines []string) map[string]any {
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"wide_screen_mode": true,
			"update_multi":     true,
		},
		"header": map[string]any{
			"title": map[string]any{
				"tag":     "plain_text",
				"content": "Mihomo 流量限流状态",
			},
			"template": template,
		},
		"body": map[string]any{
			"direction": "vertical",
			"elements": []any{
				map[string]any{
					"tag":     "markdown",
					"content": strings.Join(lines, "\n"),
				},
				map[string]any{
					"tag":  "button",
					"type": "default",
					"text": map[string]any{
						"tag":     "plain_text",
						"content": "刷新状态",
					},
					"behaviors": []map[string]any{
						{
							"type": "callback",
							"value": map[string]any{
								"action": feishuActionMihomoRefresh,
							},
						},
					},
				},
			},
		},
	}
}
