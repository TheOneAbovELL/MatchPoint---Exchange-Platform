// Package config reads the API's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the API configuration.
type Config struct {
	Addr            string
	MetricsAddr     string
	DatabaseURL     string
	RedisURL        string
	EngineAddr      string
	EngineToken     string
	EngineTimeout   time.Duration
	AccessTTL       time.Duration
	RefreshTTL      time.Duration
	CookieSecure    bool
	Origins         []string
	TrustedProxies  []string
	AdminEmail      string
	AdminPassword   string
	AuthPerMinute   int
	OrdersPerMinute int
	APIPerMinute    int
}

func get(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func list(name string) []string {
	var out []string
	for _, part := range strings.Split(os.Getenv(name), ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Load reads and validates the environment.
func Load() (Config, error) {
	var problems []error
	duration := func(name string, fallback time.Duration) time.Duration {
		raw := os.Getenv(name)
		if raw == "" {
			return fallback
		}
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			problems = append(problems, fmt.Errorf("%s: not a positive duration", name))
		}
		return d
	}
	number := func(name string, fallback int) int {
		raw := os.Getenv(name)
		if raw == "" {
			return fallback
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			problems = append(problems, fmt.Errorf("%s: not a non-negative integer", name))
		}
		return n
	}
	c := Config{
		Addr:            get("API_ADDR", ":8085"),
		MetricsAddr:     get("API_METRICS_ADDR", ":9100"),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		RedisURL:        os.Getenv("REDIS_URL"),
		EngineAddr:      get("ENGINE_ADDR", "127.0.0.1:50051"),
		EngineToken:     os.Getenv("ENGINE_TOKEN"),
		EngineTimeout:   duration("ENGINE_TIMEOUT", 3*time.Second),
		AccessTTL:       duration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTTL:      duration("REFRESH_TOKEN_TTL", 7*24*time.Hour),
		CookieSecure:    get("COOKIE_SECURE", "false") == "true",
		Origins:         list("ALLOWED_ORIGINS"),
		TrustedProxies:  list("TRUSTED_PROXIES"),
		AdminEmail:      os.Getenv("ADMIN_EMAIL"),
		AdminPassword:   os.Getenv("ADMIN_PASSWORD"),
		AuthPerMinute:   number("RATE_LIMIT_AUTH_PER_MINUTE", 30),
		OrdersPerMinute: number("RATE_LIMIT_ORDERS_PER_MINUTE", 600),
		APIPerMinute:    number("RATE_LIMIT_API_PER_MINUTE", 3000),
	}
	if c.DatabaseURL == "" {
		problems = append(problems, errors.New("DATABASE_URL is required"))
	}
	if c.EngineToken == "" {
		problems = append(problems, errors.New("ENGINE_TOKEN is required"))
	}
	return c, errors.Join(problems...)
}
