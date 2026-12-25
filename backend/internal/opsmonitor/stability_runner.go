package opsmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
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
	switch {
	case err == nil:
		m.AIStatus = "available"
	case len(m.AI) > 0:
		m.AIStatus = "partial"
	default:
		m.AIStatus = "unavailable"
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
	configDB := db
	if service != nil && service.db != nil {
		configDB = service.db
	}
	channels, issues := alertChannelsWithTargetStore(NewSQLFeishuTargetStore(configDB))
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
		for {
			sampleCtx, stop := context.WithTimeout(ctx, 30*time.Second)
			m := collectResources(process, dataPath(), map[string]*sql.DB{process: db})
			evals := stabilityEvaluations(m)
			if service != nil {
				r, err := service.Snapshot(sampleCtx, 1, 0, 1)
				if err != nil {
					log.Print("ops monitoring snapshot failed; notification state retained")
					// The failed snapshot provides no evidence about any covered rule.
					m.AIStatus = "unavailable"
					evals = evaluations{}
					evals.measure(Alert{"monitor_snapshot_unavailable", "critical", "监控数据库快照采集失败，旧告警状态保留", 1, 1}, true, nil)
				} else {
					m = r.Stability
					evals = r.evaluations
					evals.measure(Alert{"monitor_snapshot_unavailable", "critical", "", 0, 1}, false, nil)
				}
			}
			if body, err := json.Marshal(m); err == nil {
				log.Printf("ops_stability %s", body)
			}
			stop()
			for _, err := range d.Dispatch(ctx, process, evals, time.Now()) {
				log.Printf("ops alert delivery: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { cancel(); <-done }
}
