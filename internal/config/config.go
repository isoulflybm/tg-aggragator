package config

import (
	"os"
	"strconv"
	"time"
)

type Config struct {
	Addr         string
	DBPath       string
	AdminUser    string
	AdminPass    string
	CollectEvery time.Duration
	PublishEvery time.Duration
}

func Load() Config {
	return Config{
		Addr:         env("ADDR", ":4444"),
		DBPath:       env("DB_PATH", "tg_aggregator.db"),
		AdminUser:    env("ADMIN_USER", "admin"),
		AdminPass:    env("ADMIN_PASS", "admin"),
		CollectEvery: durEnv("COLLECT_EVERY", 5*time.Minute),
		PublishEvery: durEnv("PUBLISH_EVERY", 1*time.Minute),
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func durEnv(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Minute
		}
	}
	return def
}
