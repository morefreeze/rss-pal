package opsmonitor

import (
	"strings"
	"testing"
	"time"
)

func TestAIRateRecoveryUsesFreshEvidence(t *testing.T) {
	for _, task := range []string{"summary", "classification"} {
		t.Run(task, func(t *testing.T) {
			ch := &recordingChannel{}
			d := Dispatcher{Channels: map[string]AlertChannel{"test": ch}, Cooldown: time.Minute}
			now := time.Now()
			sample := func(status string, data ...AIHealth) {
				d.Dispatch(t.Context(), "api", stabilityEvaluations(Stability{AIStatus: status, AI: data}), now)
				now = now.Add(time.Minute)
			}
			metric := func(n, failed int64) AIHealth { return AIHealth{Task: task, Completed: n, Failed: failed} }
			var notices []Notice
			// Extra telemetry alerts may fire/recover while the AI rate is unknown.
			rateNotices := func() []Notice {
				notices = nil
				for _, n := range ch.notices {
					if n.Alert.Code == "ai_failure_"+task {
						notices = append(notices, n)
					}
				}
				return notices
			}
			sample("available", metric(3, 1)) // Do not start a new alert with too few samples.
			sample("available", metric(5, 1))
			sample("available", metric(3, 1))
			sample("unavailable")
			sample("partial") // The task is absent, not a sample of zero.
			if got := rateNotices(); len(got) != 1 || got[0].Recovered {
				t.Fatalf("unknown samples changed delivery: %+v", got)
			}
			for _, tc := range []struct {
				count, failed int64
				want          string
			}{
				{2, 0, "current_value=0"},
				{0, 0, "统计窗口已清空（0/0，无新样本）"},
				{10, 1, "current_value=0.1"},
			} {
				sample("available", metric(tc.count, tc.failed))
				got := rateNotices()
				last := got[len(got)-1]
				text := last.text()
				if !last.Recovered || !strings.Contains(text, tc.want) || strings.Contains(text, "current_value=unavailable") || (tc.count == 0 && (strings.Contains(text, "current_value=") || !strings.Contains(text, "WINDOW CLEARED"))) {
					t.Fatalf("bad recovery: %s", text)
				}
				sample("available", metric(5, 1))
			}
		})
	}
}

func TestFailedRecoveryIsNotRetriedWithoutHealthySample(t *testing.T) {
	for _, gap := range []string{"unknown", "firing"} {
		t.Run(gap, func(t *testing.T) {
			ch := &recordingChannel{}
			d := Dispatcher{Channels: map[string]AlertChannel{"test": ch}, Cooldown: time.Hour}
			now := time.Now()
			sample := func(count, failed int64) {
				free := .5
				d.Dispatch(t.Context(), "api", stabilityEvaluations(Stability{DiskFreeRatio: &free, AIStatus: "available", AI: []AIHealth{{Task: "summary", Completed: count, Failed: failed}}}), now)
				now = now.Add(time.Minute)
			}
			sample(5, 1)
			ch.fail = true
			sample(8, 0)
			ch.fail = false
			if gap == "unknown" {
				sample(3, 1)
			} else {
				sample(5, 2)
			}
			if len(ch.notices) != 2 || !ch.notices[1].Recovered {
				t.Fatalf("unexpected recovery retry: %+v", ch.notices)
			}
			sample(10, 1)
			if len(ch.notices) != 3 || !strings.Contains(ch.notices[2].text(), "current_value=0.1") {
				t.Fatalf("recovery did not use new observation: %+v", ch.notices)
			}
		})
	}
}

func TestCaptchaRateUsesMinimumForFiringNotForRecovery(t *testing.T) {
	ch := &recordingChannel{}
	d := Dispatcher{Channels: map[string]AlertChannel{"test": ch}, Cooldown: time.Minute}
	s := &Service{cfg: DefaultConfig()}
	now := time.Now()
	for _, sample := range [][2]int64{{4, 3}, {3, 2}, {5, 0}} {
		evals := evaluations{}
		s.evaluateCaptcha(evals, sample[0], sample[1], true)
		d.Dispatch(t.Context(), "api", evals, now)
		now = now.Add(time.Minute)
	}
	if len(ch.notices) != 2 || ch.notices[0].Recovered || !ch.notices[1].Recovered || !strings.Contains(ch.notices[1].text(), "失败 0 / 验票 5") {
		t.Fatalf("unexpected captcha notices: %+v", ch.notices)
	}
}
