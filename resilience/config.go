package resilience

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

// Initial values only; each enabled policy can be configured independently.
const (
	DefaultMaxInFlight      = 8
	DefaultRatePerSecond    = 5.0
	DefaultBurst            = 2
	DefaultMaxPending       = 32
	DefaultMaxWait          = 5 * time.Second
	DefaultCooldownFallback = time.Second
	DefaultFailureThreshold = 5
	DefaultResetAfter       = 30 * time.Second
	DefaultOpenFor          = 30 * time.Second
	DefaultMaxProbes        = 1
	DefaultSuccessThreshold = 1
)

// InFlightConfig caps logical calls including response body transfers.
type InFlightConfig struct {
	Enabled bool
	Max     int
}

// RateConfig describes a token bucket; PerSecond is a replenishment rate, not a sliding-window quota.
type RateConfig struct {
	Enabled   bool
	PerSecond float64
	Burst     int
}

// CooldownConfig gates subsequent calls after an HTTP 429.
type CooldownConfig struct {
	Enabled  bool
	Fallback time.Duration
}

// BreakerConfig classifies final Do results, excluding body read/decode errors.
// FailureStatuses replaces defaults; an empty list counts no HTTP statuses.
type BreakerConfig struct {
	Enabled                     bool
	FailureThreshold            uint32
	ResetAfter, OpenFor         time.Duration
	MaxProbes, SuccessThreshold uint32
	FailureStatuses             []int
	CountTransportErrors        bool
}

// Config is copied by New. Zero Config imposes no limits. Disabled policy values are ignored.
// MaxWait is one admission budget; it does not limit delegate execution.
// Observer callbacks are synchronous, outside locks, and may run concurrently.
type Config struct {
	InFlight          InFlightConfig
	Rate              RateConfig
	PerOperationRates map[string]RateConfig
	Cooldown          CooldownConfig
	Breaker           BreakerConfig
	MaxPending        int
	MaxWait           time.Duration
	Observer          func(context.Context, Event)
}

// DefaultConfig returns fresh values with every policy disabled.
func DefaultConfig() Config {
	return Config{
		InFlight:          InFlightConfig{Max: DefaultMaxInFlight},
		Rate:              RateConfig{PerSecond: DefaultRatePerSecond, Burst: DefaultBurst},
		PerOperationRates: make(map[string]RateConfig),
		Cooldown:          CooldownConfig{Fallback: DefaultCooldownFallback},
		Breaker:           BreakerConfig{FailureThreshold: DefaultFailureThreshold, ResetAfter: DefaultResetAfter, OpenFor: DefaultOpenFor, MaxProbes: DefaultMaxProbes, SuccessThreshold: DefaultSuccessThreshold, FailureStatuses: []int{500, 502, 503, 504}, CountTransportErrors: true},
		MaxPending:        DefaultMaxPending, MaxWait: DefaultMaxWait,
	}
}

func validRate(cfg RateConfig) bool {
	return !cfg.Enabled || (cfg.PerSecond > 0 && !math.IsNaN(cfg.PerSecond) && !math.IsInf(cfg.PerSecond, 0) && cfg.Burst > 0)
}

func copyConfig(cfg Config) (Config, error) {
	if cfg.MaxPending < 0 || cfg.MaxWait < 0 {
		return Config{}, errors.New("outline resilience: negative admission budget")
	}
	if cfg.InFlight.Enabled && cfg.InFlight.Max <= 0 {
		return Config{}, errors.New("outline resilience: in-flight Max must be positive")
	}
	if !validRate(cfg.Rate) {
		return Config{}, errors.New("outline resilience: invalid global rate")
	}
	rates := make(map[string]RateConfig, len(cfg.PerOperationRates))
	for op, rate := range cfg.PerOperationRates {
		if !validRate(rate) {
			return Config{}, fmt.Errorf("outline resilience: invalid per-operation rate")
		}
		rates[op] = rate
	}
	cfg.PerOperationRates = rates
	if cfg.Cooldown.Enabled && cfg.Cooldown.Fallback < 0 {
		return Config{}, errors.New("outline resilience: negative cooldown fallback")
	}
	b := cfg.Breaker
	if b.Enabled {
		if b.FailureThreshold == 0 || b.ResetAfter <= 0 || b.OpenFor <= 0 || b.MaxProbes == 0 || b.SuccessThreshold == 0 {
			return Config{}, errors.New("outline resilience: invalid breaker thresholds")
		}
		for _, status := range b.FailureStatuses {
			if status < 100 || status > 599 {
				return Config{}, errors.New("outline resilience: invalid breaker status")
			}
		}
	}
	cfg.Breaker.FailureStatuses = append([]int(nil), b.FailureStatuses...)
	return cfg, nil
}
