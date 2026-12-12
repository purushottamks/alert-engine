// Package config reads the settings from the environment.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// Config holds the settings of the server.
type Config struct {
	Addr             string
	DBPath           string
	APIKey           string
	EvalToken        string
	CreditsPerMinute int
	FeedSymbolLimit  int
	Feed             bool

	// The assistant is off unless all three are set.
	AzureEndpoint   string
	AzureDeployment string
	AzureKey        string
}

// Load reads envFile, if it exists, and then the environment, which wins.
func Load(envFile string) (Config, error) {
	if err := loadFile(envFile); err != nil {
		return Config{}, err
	}
	c := Config{
		Addr:      text("ADDR", ":8080"),
		DBPath:    text("DB_PATH", "alerts.db"),
		APIKey:    os.Getenv("TWELVEDATA_API_KEY"),
		EvalToken: os.Getenv("EVAL_TOKEN"),
		Feed:      text("FEED", "on") != "off",

		AzureEndpoint:   os.Getenv("AZURE_OPENAI_ENDPOINT"),
		AzureDeployment: os.Getenv("AZURE_OPENAI_DEPLOYMENT"),
		AzureKey:        os.Getenv("AZURE_OPENAI_KEY"),
	}
	var errCredits, errLimit error
	c.CreditsPerMinute, errCredits = number("CREDITS_PER_MINUTE", 610)
	c.FeedSymbolLimit, errLimit = number("FEED_SYMBOL_LIMIT", 500)
	return c, errors.Join(errCredits, errLimit)
}

func text(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func number(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive number", key)
	}
	return n, nil
}

func loadFile(path string) (err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(lines.Text()), "=")
		if !ok || strings.HasPrefix(key, "#") || os.Getenv(key) != "" {
			continue
		}
		if err := os.Setenv(key, strings.Trim(value, `"'`)); err != nil {
			return fmt.Errorf("set %s: %w", key, err)
		}
	}
	return lines.Err()
}
