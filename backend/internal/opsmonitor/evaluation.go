package opsmonitor

import "sort"

// A missing rule evaluation is unknown, never an implicit recovery.
type evaluationState uint8

const (
	unknown evaluationState = iota
	firing
	healthy
)

type evaluation struct {
	state       evaluationState
	alert       Alert
	observation observation
}

type observation struct {
	value   float64
	samples *observationSamples
}

type observationSamples struct {
	completed, failed int64
	unit              string
}

type evaluations map[string]evaluation

func (e evaluations) measure(a Alert, active bool, samples *observationSamples) {
	state := healthy
	if active {
		state = firing
	}
	e[a.Code] = evaluation{state: state, alert: a, observation: observation{value: a.Value, samples: samples}}
}

func (e evaluations) firingAlerts() []Alert {
	alerts := make([]Alert, 0, len(e))
	for _, v := range e {
		if v.state == firing {
			alerts = append(alerts, v.alert)
		}
	}
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Code < alerts[j].Code })
	return alerts
}
