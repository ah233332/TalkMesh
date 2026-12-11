package main

import (
	"log/slog"
	"os"
	"strconv"
	"time"
)

type Config struct {
	TCPAddr   string //tcp监听地址
	WebAddr   string //网页监听地址
	RedisAddr string //redis地址

	RedisMaxIdle     int           //连接池最大空闲数
	RedisMaxActive   int           //连接池最大连接数
	RedisIdleTimeout time.Duration //空闲连接超时

}

func loadConfig() Config {
	cfg := Config{
		TCPAddr:          getEnv("TALKMESH_TCP_ADDR", "127.0.0.1:8899"),
		WebAddr:          getEnv("TALKMESH_WEB_ADDR", "127.0.0.1:8900"),
		RedisAddr:        getEnv("TALKMESH_REDIS_ADDR", "localhost:6379"),
		RedisMaxIdle:     getEnvInt("TALKMESH_REDIS_MAX_IDLE", 16),
		RedisMaxActive:   getEnvInt("TALKMESH_REDIS_MAX_ACTIVE", 0),
		RedisIdleTimeout: getEnvSeconds("TALKMESH_REDIS_IDLE_TIMEOUT", 300*time.Second),
	}

	return cfg
}

func getEnv(key, def string) string {
	v := os.Getenv(key)
	if v == "" {
		v = def
	}
	return v
}

func getEnvInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		slog.Warn("环境变量不是整数，使用默认值", "key", key, "value", v, "default", def)
		return def
	}
	return n
}

func getEnvSeconds(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if n <= 0 || err != nil {
		slog.Warn("环境变量不是正整数，使用默认值", "key", key, "value", v, "default", def)
		return def
	}
	return time.Duration(n) * time.Second
}
