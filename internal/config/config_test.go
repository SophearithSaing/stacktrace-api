package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestLoad checks valid and invalid ports.
func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		port    string
		want    int
		wantErr bool
	}{
		{name: "empty", wantErr: true},
		{name: "custom", port: "8080", want: 8080},
		{name: "minimum", port: "1", want: 1},
		{name: "maximum", port: "65535", want: 65535},
		{name: "not a number", port: "abc", wantErr: true},
		{name: "zero", port: "0", wantErr: true},
		{name: "negative", port: "-1", wantErr: true},
		{name: "too large", port: "65536", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setTestEnv(t)
			t.Setenv("PORT", tt.port)
			cfg, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr = %v", err, tt.wantErr)
			}
			if err == nil && cfg.Port != tt.want {
				t.Errorf("Load().Port = %d, want %d", cfg.Port, tt.want)
			}
		})
	}
}

// TestLoadValues checks that required settings load and optional settings use their defaults.
func TestLoadValues(t *testing.T) {
	setTestEnv(t)
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		AppEnv:              AppEnvDevelopment,
		Port:                3000,
		ClientURL:           "http://localhost:4200",
		DBURL:               "postgresql://localhost:5432/test",
		JWTSecret:           "test-secret",
		JWTIssuer:           "synaptic-api",
		JWTAudience:         "synaptic-web",
		JWTAccessExpiresIn:  15 * time.Minute,
		JWTRefreshExpiresIn: 168 * time.Hour,
		TogetherAPIKey:      "test-api-key",
		TogetherModel:       "test-model",
		TogetherMaxTokens:   16384,
	}
	if got != want {
		t.Error("configuration does not match environment values")
	}
}

// TestLoadOverrides checks that each setting can be supplied through the environment.
func TestLoadOverrides(t *testing.T) {
	setTestEnv(t)
	for name, value := range map[string]string{
		"APP_ENV":                "production",
		"PORT":                   "8080",
		"CLIENT_URL":             "https://example.com",
		"DB_URL":                 "postgresql://db:5432/app",
		"JWT_SECRET":             "custom-secret",
		"JWT_ISSUER":             "custom-api",
		"JWT_AUDIENCE":           "custom-web",
		"JWT_ACCESS_EXPIRES_IN":  "30m",
		"JWT_REFRESH_EXPIRES_IN": "24h",
		"TOGETHER_API_KEY":       "custom-key",
		"TOGETHER_MODEL":         "custom-model",
		"TOGETHER_MAX_TOKENS":    "32768",
		"ADMIN_PASSWORD":         "custom-admin-password",
	} {
		t.Setenv(name, value)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		AppEnv:              AppEnvProduction,
		Port:                8080,
		ClientURL:           "https://example.com",
		DBURL:               "postgresql://db:5432/app",
		JWTSecret:           "custom-secret",
		JWTIssuer:           "custom-api",
		JWTAudience:         "custom-web",
		JWTAccessExpiresIn:  30 * time.Minute,
		JWTRefreshExpiresIn: 24 * time.Hour,
		TogetherAPIKey:      "custom-key",
		TogetherModel:       "custom-model",
		TogetherMaxTokens:   32768,
		AdminPassword:       "custom-admin-password",
	}
	if got != want {
		t.Error("configuration does not match environment overrides")
	}
}

// TestLoadInvalid checks that invalid or missing settings identify the variable.
func TestLoadInvalid(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{"APP_ENV", "staging"},
		{"DB_URL", ""},
		{"JWT_SECRET", ""},
		{"JWT_SECRET", "   "},
		{"TOGETHER_API_KEY", ""},
		{"TOGETHER_MAX_TOKENS", "invalid"},
		{"TOGETHER_MAX_TOKENS", "0"},
		{"TOGETHER_MAX_TOKENS", "-1"},
		{"JWT_ACCESS_EXPIRES_IN", "invalid"},
		{"JWT_ACCESS_EXPIRES_IN", "0s"},
		{"JWT_ACCESS_EXPIRES_IN", "-1m"},
		{"JWT_REFRESH_EXPIRES_IN", "7d"},
		{"JWT_REFRESH_EXPIRES_IN", "0s"},
		{"JWT_REFRESH_EXPIRES_IN", "-1h"},
	}
	for _, tt := range tests {
		t.Run(tt.name+"/"+tt.value, func(t *testing.T) {
			setTestEnv(t)
			t.Setenv(tt.name, tt.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tt.name) {
				t.Fatalf("expected an error identifying %s", tt.name)
			}
		})
	}
}

// TestLoadRequired checks every setting rejects missing, empty, or whitespace-only values.
func TestLoadRequired(t *testing.T) {
	for _, name := range []string{
		"APP_ENV", "PORT", "CLIENT_URL", "DB_URL", "JWT_SECRET",
		"JWT_ISSUER", "JWT_AUDIENCE", "JWT_ACCESS_EXPIRES_IN",
		"JWT_REFRESH_EXPIRES_IN", "TOGETHER_API_KEY", "TOGETHER_MODEL",
	} {
		for _, state := range []string{"missing", "empty", "whitespace"} {
			t.Run(name+"/"+state, func(t *testing.T) {
				setTestEnv(t)
				switch state {
				case "missing":
					if err := os.Unsetenv(name); err != nil {
						t.Fatal(err)
					}
				case "empty":
					t.Setenv(name, "")
				case "whitespace":
					t.Setenv(name, " \t ")
				}
				_, err := Load()
				if err == nil || err.Error() != name+" is required" {
					t.Fatalf("expected %s is required, got %v", name, err)
				}
			})
		}
	}
}

// setTestEnv isolates tests from the process environment and supplies all settings.
func setTestEnv(t *testing.T) {
	t.Helper()
	for name, value := range map[string]string{
		"APP_ENV":                "development",
		"PORT":                   "3000",
		"CLIENT_URL":             "http://localhost:4200",
		"JWT_ISSUER":             "synaptic-api",
		"JWT_AUDIENCE":           "synaptic-web",
		"JWT_ACCESS_EXPIRES_IN":  "15m",
		"JWT_REFRESH_EXPIRES_IN": "168h",
	} {
		t.Setenv(name, value)
	}
	t.Setenv("DB_URL", "postgresql://localhost:5432/test")
	t.Setenv("JWT_SECRET", "test-secret")
	t.Setenv("TOGETHER_API_KEY", "test-api-key")
	t.Setenv("TOGETHER_MODEL", "test-model")
	t.Setenv("TOGETHER_MAX_TOKENS", "")
	t.Setenv("ADMIN_PASSWORD", "")
}
