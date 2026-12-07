// Package config loads server settings from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Supported application environments.
const (
	AppEnvDevelopment = "development"
	AppEnvProduction  = "production"
)

// Config holds the server settings.
type Config struct {
	AppEnv              string
	Port                int
	ClientURL           string
	DBURL               string
	JWTSecret           string
	JWTIssuer           string
	JWTAudience         string
	JWTAccessExpiresIn  time.Duration
	JWTRefreshExpiresIn time.Duration
	TogetherAPIKey      string
	TogetherModel       string
	TogetherMaxTokens   int
	AdminPassword       string
}

// Load reads server settings and validates required environment variables.
func Load() (Config, error) {
	appEnv, err := required("APP_ENV")
	if err != nil {
		return Config{}, err
	}
	if appEnv != AppEnvDevelopment && appEnv != AppEnvProduction {
		return Config{}, fmt.Errorf("APP_ENV must be development or production")
	}

	portValue, err := required("PORT")
	if err != nil {
		return Config{}, err
	}
	port, err := strconv.Atoi(portValue)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("PORT must be an integer between 1 and 65535")
	}

	clientURL, err := required("CLIENT_URL")
	if err != nil {
		return Config{}, err
	}

	dbURL, err := required("DB_URL")
	if err != nil {
		return Config{}, err
	}

	jwtSecret, err := required("JWT_SECRET")
	if err != nil {
		return Config{}, err
	}

	jwtIssuer, err := required("JWT_ISSUER")
	if err != nil {
		return Config{}, err
	}

	jwtAudience, err := required("JWT_AUDIENCE")
	if err != nil {
		return Config{}, err
	}

	jwtAccessExpiresIn, err := duration("JWT_ACCESS_EXPIRES_IN")
	if err != nil {
		return Config{}, err
	}

	jwtRefreshExpiresIn, err := duration("JWT_REFRESH_EXPIRES_IN")
	if err != nil {
		return Config{}, err
	}

	togetherAPIKey, err := required("TOGETHER_API_KEY")
	if err != nil {
		return Config{}, err
	}
	togetherModel, err := required("TOGETHER_MODEL")
	if err != nil {
		return Config{}, err
	}
	togetherMaxTokens := 16384
	if raw := strings.TrimSpace(os.Getenv("TOGETHER_MAX_TOKENS")); raw != "" {
		togetherMaxTokens, err = strconv.Atoi(raw)
		if err != nil || togetherMaxTokens < 1 {
			return Config{}, fmt.Errorf("TOGETHER_MAX_TOKENS must be a positive integer")
		}
	}

	return Config{
		AppEnv:              appEnv,
		Port:                port,
		ClientURL:           clientURL,
		DBURL:               dbURL,
		JWTSecret:           jwtSecret,
		JWTIssuer:           jwtIssuer,
		JWTAudience:         jwtAudience,
		JWTAccessExpiresIn:  jwtAccessExpiresIn,
		JWTRefreshExpiresIn: jwtRefreshExpiresIn,
		TogetherAPIKey:      togetherAPIKey,
		TogetherModel:       togetherModel,
		TogetherMaxTokens:   togetherMaxTokens,
		AdminPassword:       os.Getenv("ADMIN_PASSWORD"),
	}, nil
}

// required reads an environment variable and rejects missing or blank values.
func required(name string) (string, error) {
	value := os.Getenv(name)
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return value, nil
}

// duration reads a positive Go duration without exposing invalid values in errors.
func duration(name string) (time.Duration, error) {
	raw, err := required(name)
	if err != nil {
		return 0, err
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive Go duration (e.g. 15m or 168h)", name)
	}
	return value, nil
}
