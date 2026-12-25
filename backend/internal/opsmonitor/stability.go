package opsmonitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type AIHealth struct {
	Task           string  `json:"task"`
	Completed      int64   `json:"completed"`
	Failed         int64   `json:"failed"`
	TerminalFailed int64   `json:"terminal_failed"`
	FailureRatio   float64 `json:"failure_ratio"`
}
type PoolHealth struct {
	Open                int     `json:"open"`
	InUse               int     `json:"in_use"`
	Idle                int     `json:"idle"`
	MaxOpen             int     `json:"max_open"`
	WaitCount           int64   `json:"wait_count"`
	WaitDurationSeconds float64 `json:"wait_duration_seconds"`
}
type Stability struct {
	Process       string                `json:"process"`
	At            time.Time             `json:"at"`
	AI            []AIHealth            `json:"ai"`
	AIStatus      string                `json:"ai_status"`
	Pools         map[string]PoolHealth `json:"pools"`
	DiskPath      string                `json:"disk_path"`
	DiskFreeRatio *float64              `json:"disk_free_ratio"`
	HeapAlloc     uint64                `json:"heap_alloc_bytes"`
	RuntimeSys    uint64                `json:"runtime_sys_bytes"`
	CgroupBytes   *uint64               `json:"cgroup_bytes"`
	CgroupLimit   *uint64               `json:"cgroup_limit_bytes"`
}

func collectResources(process, path string, pools map[string]*sql.DB) Stability {
	m := Stability{Process: process, At: time.Now().UTC(), DiskPath: path, AIStatus: "not_collected", AI: []AIHealth{}, Pools: map[string]PoolHealth{}}
	for name, db := range pools {
		s := db.Stats()
		m.Pools[name] = PoolHealth{s.OpenConnections, s.InUse, s.Idle, s.MaxOpenConnections, s.WaitCount, s.WaitDuration.Seconds()}
	}
	var stat unix.Statfs_t
	if unix.Statfs(path, &stat) == nil && stat.Blocks > 0 {
		ratio := float64(stat.Bavail) / float64(stat.Blocks)
		m.DiskFreeRatio = &ratio
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	m.HeapAlloc, m.RuntimeSys = mem.HeapAlloc, mem.Sys
	m.CgroupBytes, m.CgroupLimit = readCgroup(os.ReadFile)
	return m
}

func readCgroup(read func(string) ([]byte, error)) (*uint64, *uint64) {
	for _, paths := range [][2]string{{"/sys/fs/cgroup/memory.current", "/sys/fs/cgroup/memory.max"}, {"/sys/fs/cgroup/memory/memory.usage_in_bytes", "/sys/fs/cgroup/memory/memory.limit_in_bytes"}} {
		a, e1 := read(paths[0])
		b, e2 := read(paths[1])
		used, e3 := strconv.ParseUint(strings.TrimSpace(string(a)), 10, 64)
		limit, e4 := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		if e1 == nil && e2 == nil && e3 == nil && e4 == nil && limit > 0 && limit < 1<<60 {
			return &used, &limit
		}
	}
	return nil, nil
}

// These are latest task outcomes in the last hour, not an attempt-event ledger.
// Exclude unexpired leases and the classification five-minute execution grace.
// Terminal counts are current backlog across all ages, including expired leases.
// Recent outcomes and all-age terminal candidates use separate indexable
// predicates. Keep these queries aligned with 083_ops_alert_indexes.sql.
var aiHealthQueries = []struct{ task, recent, terminal string }{
	{"summary", `SELECT count(*) FILTER(WHERE state IN ('done','failed') OR (state='running' AND lease_expires_at <= $2)),
 count(*) FILTER(WHERE state='failed' OR (state='running' AND lease_expires_at <= $2))
 FROM article_summary_jobs WHERE updated_at >= $1 AND updated_at <= $2 AND (state='done' OR attempts > 0)`,
		`SELECT count(*) FROM article_summary_jobs WHERE attempts >= 3 AND state IN ('failed','running') AND (state='failed' OR lease_expires_at <= $1)`},
	{"classification", `SELECT count(*) FILTER(WHERE category IS NOT NULL OR classification_attempted_at <= $2::timestamptz - interval '5 minutes'),
 count(*) FILTER(WHERE category IS NULL AND classification_attempted_at <= $2::timestamptz - interval '5 minutes')
 FROM articles WHERE classification_attempted_at >= $1 AND classification_attempted_at <= $2 AND classification_attempts > 0`,
		`SELECT count(*) FROM articles WHERE classification_attempts >= 3 AND category IS NULL AND classification_attempted_at <= $1::timestamptz - interval '5 minutes'`},
}

func collectAI(ctx context.Context, db *sql.DB, now time.Time) ([]AIHealth, error) {
	result := []AIHealth{}
	var failures []error
	for _, q := range aiHealthQueries {
		m := AIHealth{Task: q.task}
		if err := db.QueryRowContext(ctx, q.recent, now.Add(-time.Hour), now).Scan(&m.Completed, &m.Failed); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := db.QueryRowContext(ctx, q.terminal, now).Scan(&m.TerminalFailed); err != nil {
			failures = append(failures, err)
			continue
		}
		if m.Completed > 0 {
			m.FailureRatio = float64(m.Failed) / float64(m.Completed)
		}
		result = append(result, m)
	}
	return result, errors.Join(failures...)
}

// Firing needs sufficient samples; recovery also needs evidence, not merely
// the disappearance of a firing rule from a snapshot.
func stabilityEvaluations(m Stability) evaluations {
	e := evaluations{}
	if m.AIStatus == "available" || m.AIStatus == "partial" {
		for _, ai := range m.AI {
			if ai.Completed >= 5 || ai.Failed == 0 {
				var ratio float64
				if ai.Completed > 0 {
					ratio = float64(ai.Failed) / float64(ai.Completed)
				}
				e.measure(Alert{"ai_failure_" + ai.Task, "warning", fmt.Sprintf("%s 最近一小时任务失败率达到 20%%（失败 %d / 完成 %d，重试耗尽 %d 个）", ai.Task, ai.Failed, ai.Completed, ai.TerminalFailed), ratio, .2}, ai.Completed >= 5 && ratio >= .2, &observationSamples{completed: ai.Completed, failed: ai.Failed, unit: "完成"})
			}
			e.measure(Alert{"ai_terminal_" + ai.Task, "warning", fmt.Sprintf("%s 存在 %d 个重试耗尽任务（已跳过，不阻塞后续任务）", ai.Task, ai.TerminalFailed), float64(ai.TerminalFailed), 1}, ai.TerminalFailed > 0, nil)
		}
	}
	for name, p := range m.Pools {
		if p.MaxOpen > 0 {
			ratio := float64(p.InUse) / float64(p.MaxOpen)
			e.measure(Alert{"db_pool_" + name, "warning", "数据库连接池使用率达到 90%", ratio, .9}, ratio >= .9, nil)
		}
	}
	if m.DiskFreeRatio == nil {
		e.measure(Alert{"disk_unavailable", "warning", "无法采集数据目录磁盘水位", 1, 1}, true, nil)
	} else {
		e.measure(Alert{"disk_unavailable", "warning", "", 0, 1}, false, nil)
		e.measure(Alert{"disk_free", "critical", fmt.Sprintf("数据目录 %s 可用空间不足 10%%", m.DiskPath), *m.DiskFreeRatio, .1}, *m.DiskFreeRatio <= .1, nil)
	}
	if m.CgroupBytes != nil && m.CgroupLimit != nil && *m.CgroupLimit > 0 {
		ratio := float64(*m.CgroupBytes) / float64(*m.CgroupLimit)
		e.measure(Alert{"memory_usage", "warning", "容器内存使用率达到 90%", ratio, .9}, ratio >= .9, nil)
	}
	if m.AIStatus != "not_collected" && m.AIStatus != "" {
		missing := m.AIStatus != "available"
		var value float64
		if missing {
			value = 1
		}
		e.measure(Alert{"ai_metrics_unavailable", "warning", "AI 任务状态采集失败", value, 1}, missing, nil)
	}
	return e
}
