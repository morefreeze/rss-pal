package config

import "time"

func DefaultAPIPool() PoolConfig    { return defaultPool(40, 10) }
func DefaultWorkerPool() PoolConfig { return defaultPool(20, 5) }
func DefaultAdminPool() PoolConfig  { return defaultPool(10, 2) }

func defaultPool(open, idle int) PoolConfig {
	return PoolConfig{open, idle, 30 * time.Minute, 5 * time.Minute}
}

// WithDefaults also protects constructors used with hand-built configs from
// database/sql's unlimited-pool default. Zero idle connections is supported.
func (p PoolConfig) WithDefaults(d PoolConfig) PoolConfig {
	if p == (PoolConfig{}) {
		return d
	}
	if p.MaxOpenConns <= 0 {
		p.MaxOpenConns = d.MaxOpenConns
	}
	if p.MaxIdleConns < 0 {
		p.MaxIdleConns = d.MaxIdleConns
	}
	if p.MaxIdleConns > p.MaxOpenConns {
		p.MaxIdleConns = p.MaxOpenConns
	}
	if p.ConnMaxLifetime <= 0 {
		p.ConnMaxLifetime = d.ConnMaxLifetime
	}
	if p.ConnMaxIdleTime <= 0 {
		p.ConnMaxIdleTime = d.ConnMaxIdleTime
	}
	return p
}

func loadPool(prefix string, d PoolConfig) PoolConfig {
	return (PoolConfig{
		MaxOpenConns:    getEnvIntBounded(prefix+"_MAX_OPEN_CONNS", d.MaxOpenConns, 1, 0),
		MaxIdleConns:    getEnvIntBounded(prefix+"_MAX_IDLE_CONNS", d.MaxIdleConns, 0, 0),
		ConnMaxLifetime: positiveDuration(prefix+"_CONN_MAX_LIFETIME", d.ConnMaxLifetime),
		ConnMaxIdleTime: positiveDuration(prefix+"_CONN_MAX_IDLE_TIME", d.ConnMaxIdleTime),
	}).WithDefaults(d)
}

func positiveDuration(key string, fallback time.Duration) time.Duration {
	d, err := time.ParseDuration(getEnv(key, ""))
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}
