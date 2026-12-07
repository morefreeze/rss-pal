package opsmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"strings"
	"time"
)

func dataPath() string { return envDefault("OPS_MONITOR_DISK_PATH", envDefault("BACKUP_DIR", ".")) }

func (s *Service) stability(ctx context.Context) Stability {
	pools := map[string]*sql.DB{"admin": s.db}
	if s.appDB != nil {
		pools["api"] = s.appDB
	}
	collect := s.resources
	if collect == nil {
		collect = collectResources
	}
	m := collect("api", dataPath(), pools)
	var err error
	m.AI, err = collectAI(ctx, s.db, m.At)
	if err != nil {
		m.AIStatus = "unavailable"
	} else {
		m.AIStatus = "available"
	}
	return m
}

func (s *Service) WithAppDB(db *sql.DB) *Service { s.appDB = db; return s }

// One loop per process: API owns shared task/operational alerts; worker owns
// only its local pool, disk and memory. Snapshot GET requests never send mail.
// JSON logs retain samples using the deployment's rotating container logs.
func StartStabilityMonitor(process string, db *sql.DB, service *Service) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	channels, issues := alertChannels()
	for _, issue := range issues {
		log.Printf("ops alert configuration: %s", issue)
	}
	cooldown := 30 * time.Minute
	if value := os.Getenv("OPS_ALERT_COOLDOWN"); value != "" {
		if v, err := time.ParseDuration(value); err == nil && v >= time.Minute {
			cooldown = v
		} else {
			log.Print("invalid OPS_ALERT_COOLDOWN; using 30m")
		}
	}
	d := Dispatcher{Channels: channels, Cooldown: cooldown}
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var previous []Alert
		for {
			sampleCtx, stop := context.WithTimeout(ctx, 30*time.Second)
			m := collectResources(process, dataPath(), map[string]*sql.DB{process: db})
			alerts := stabilityAlerts(m)
			if service != nil {
				// Preserve the complete previous incident set on snapshot failure;
				// a failed observation must never produce false recoveries.
				r, err := service.Snapshot(sampleCtx, 1, 0, 1)
				if err != nil {
					log.Print("ops monitoring snapshot failed; notification state retained")
					alerts = append(alerts, previous...)
					alerts = append(alerts, Alert{"monitor_snapshot_unavailable", "critical", "监控数据库快照采集失败，旧告警状态保留", 1, 1})
				} else {
					m = r.Stability
					alerts = r.Alerts
					if m.AIStatus == "unavailable" {
						for _, a := range previous {
							if strings.HasPrefix(a.Code, "ai_failure_") || strings.HasPrefix(a.Code, "ai_terminal_") {
								alerts = append(alerts, a)
							}
						}
					}
					previous = alerts
				}
			}
			if body, err := json.Marshal(m); err == nil {
				log.Printf("ops_stability %s", body)
			}
			for _, err := range d.Dispatch(sampleCtx, process, alerts, time.Now()) {
				log.Printf("ops alert delivery: %v", err)
			}
			stop()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { cancel(); <-done }
}
