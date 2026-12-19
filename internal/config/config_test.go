package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "s")
	t.Setenv("SERVICE_API_KEY", "k")
}

func TestLoad_Defaults(t *testing.T) {
	setRequired(t)
	for _, k := range []string{"PORT", "JWT_ISSUER", "JWT_AUDIENCE", "FRANCHISE_SERVICE_URL", "LOG_LEVEL"} {
		t.Setenv(k, "")
	}
	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "8085", cfg.Port)
	assert.Equal(t, "goodfood-auth", cfg.JWTIssuer)
	assert.Equal(t, "goodfood-api", cfg.JWTAudience)
	assert.Equal(t, "http://franchise-service:8089", cfg.FranchiseServiceURL)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "postgres://x", cfg.DatabaseURL)
	assert.Equal(t, "s", cfg.JWTSecret)
	assert.Equal(t, "k", cfg.ServiceAPIKey)
}

func TestLoad_Overrides(t *testing.T) {
	setRequired(t)
	t.Setenv("PORT", "9000")
	t.Setenv("LOG_LEVEL", "debug")
	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "9000", cfg.Port)
	assert.Equal(t, "debug", cfg.LogLevel)
}

func TestLoad_MissingRequired(t *testing.T) {
	for _, missing := range []string{"DATABASE_URL", "JWT_SECRET", "SERVICE_API_KEY"} {
		t.Run(missing, func(t *testing.T) {
			setRequired(t)
			t.Setenv(missing, "")
			cfg, err := Load()
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), missing)
		})
	}
}
