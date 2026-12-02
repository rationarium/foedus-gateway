// Package config reads the gateway's configuration from the environment.
package config

import (
	"fmt"
	"os"
)

// Config is everything the gateway reads from its environment.
type Config struct {
	Listen              string // GATEWAY_LISTEN
	PublicURL           string // PUBLIC_URL: the node URL, the renderer's RENDERER_URL and every token's aud
	RendererInternalURL string // RENDERER_INTERNAL_URL
	ProblemJWTSecret    string // PROBLEM_JWT_SECRET
	GitHubClientID      string // GITHUB_CLIENT_ID
	GitHubClientSecret  string // GITHUB_CLIENT_SECRET
	SessionKey          string // SESSION_KEY
	DBPath              string // DB_PATH
	LogDir              string // LOG_DIR
	GitHubURL           string // GITHUB_URL
	GitHubAPIURL        string // GITHUB_API_URL
}

// FromEnv reads Config, applying defaults, and reports the first missing
// required variable.
func FromEnv() (Config, error) {
	c := Config{
		Listen:              env("GATEWAY_LISTEN", ":8080"),
		PublicURL:           os.Getenv("PUBLIC_URL"),
		RendererInternalURL: env("RENDERER_INTERNAL_URL", "http://renderer:3000"),
		ProblemJWTSecret:    os.Getenv("PROBLEM_JWT_SECRET"),
		GitHubClientID:      os.Getenv("GITHUB_CLIENT_ID"),
		GitHubClientSecret:  os.Getenv("GITHUB_CLIENT_SECRET"),
		SessionKey:          os.Getenv("SESSION_KEY"),
		DBPath:              env("DB_PATH", "/var/lib/foedus-gateway/gateway.db"),
		LogDir:              env("LOG_DIR", "/var/lib/foedus-gateway/logs"),
		GitHubURL:           env("GITHUB_URL", "https://github.com"),
		GitHubAPIURL:        env("GITHUB_API_URL", "https://api.github.com"),
	}
	for name, v := range map[string]string{
		"PUBLIC_URL":         c.PublicURL,
		"PROBLEM_JWT_SECRET": c.ProblemJWTSecret,
		"SESSION_KEY":        c.SessionKey,
	} {
		if v == "" {
			return c, fmt.Errorf("%s is not set", name)
		}
	}
	return c, nil
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
