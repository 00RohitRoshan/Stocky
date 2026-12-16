package config

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/joho/godotenv"
)

// Config holds all application settings loaded from environment variables.
type Config struct {
	Port                       string
	GinMode                    string
	LogLevel                   string
	Timezone                   *time.Location
	TimezoneName               string
	DBHost                     string
	DBPort                     string
	DBUser                     string
	DBPassword                 string
	DBName                     string
	DBSSLMode                  string
	PriceUpdateIntervalMinutes int
	PriceStaleThresholdMinutes int
	PriceAPIFailureRate        float64
}

// Load reads configuration from .env (if present) and OS environment variables.
func Load() (*Config, error) {
	// Best-effort load of .env; in production/docker env vars may already be set.
	_ = godotenv.Load()

	tzName := getEnv("APP_TIMEZONE", "Asia/Kolkata")
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		// Fallback to fixed IST (+05:30) if tzdata is missing on minimal OS images.
		if tzName == "Asia/Kolkata" {
			loc = time.FixedZone("IST", 5*3600+30*60)
		} else {
			return nil, fmt.Errorf("invalid APP_TIMEZONE %q: %w", tzName, err)
		}
	}

	updateInterval, err := getEnvInt("PRICE_UPDATE_INTERVAL_MINUTES", 60)
	if err != nil || updateInterval <= 0 {
		updateInterval = 60
	}

	staleThreshold, err := getEnvInt("PRICE_STALE_THRESHOLD_MINUTES", 120)
	if err != nil || staleThreshold <= 0 {
		staleThreshold = 120
	}

	failRate, err := getEnvFloat("PRICE_API_FAILURE_RATE", 0.0)
	if err != nil || failRate < 0 || failRate > 1 {
		failRate = 0.0
	}

	return &Config{
		Port:                       getEnv("PORT", "8080"),
		GinMode:                    getEnv("GIN_MODE", "debug"),
		LogLevel:                   getEnv("LOG_LEVEL", "info"),
		Timezone:                   loc,
		TimezoneName:               tzName,
		DBHost:                     getEnv("DB_HOST", "localhost"),
		DBPort:                     getEnv("DB_PORT", "5432"),
		DBUser:                     getEnv("DB_USER", "postgres"),
		DBPassword:                 getEnv("DB_PASSWORD", "postgres"),
		DBName:                     getEnv("DB_NAME", "assignment"),
		DBSSLMode:                  getEnv("DB_SSLMODE", "disable"),
		PriceUpdateIntervalMinutes: updateInterval,
		PriceStaleThresholdMinutes: staleThreshold,
		PriceAPIFailureRate:        failRate,
	}, nil
}

// DSN builds the PostgreSQL connection string.
func (c *Config) DSN() string {
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		c.DBHost, c.DBPort, c.DBUser, c.DBPassword, c.DBName, c.DBSSLMode,
	)
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	return strconv.Atoi(v)
}

func getEnvFloat(key string, fallback float64) (float64, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	return strconv.ParseFloat(v, 64)
}
