// Package config loads the tool's YAML configuration strictly: unknown keys
// are errors, so a typo never silently falls back to a default.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// DecodeStrict decodes one YAML document into out, rejecting unknown keys.
// An empty document is not an error (out is left untouched).
func DecodeStrict(r io.Reader, out any) error {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

// DefaultUserKeyEnv is the environment variable holding the NerdGraph user key.
const DefaultUserKeyEnv = "NEW_RELIC_USER_KEY"

// NewRelic configures the source account. The API key itself is never in the
// file; only the name of the environment variable that holds it.
type NewRelic struct {
	Region     string `yaml:"region"`     // US | EU
	AccountID  int64  `yaml:"accountId"`  // numeric NR account id
	UserKeyEnv string `yaml:"userKeyEnv"` // default NEW_RELIC_USER_KEY
}

// Config is the config file for the discover command.
type Config struct {
	NewRelic NewRelic `yaml:"newrelic"`
	OutDir   string   `yaml:"outDir"`
}

// Validate applies defaults and checks required fields.
func (c *Config) Validate() error {
	c.NewRelic.Region = strings.ToUpper(strings.TrimSpace(c.NewRelic.Region))
	if c.NewRelic.Region == "" {
		c.NewRelic.Region = "US"
	}
	if c.NewRelic.Region != "US" && c.NewRelic.Region != "EU" {
		return fmt.Errorf("config: newrelic.region must be US or EU, got %q", c.NewRelic.Region)
	}
	if c.NewRelic.AccountID <= 0 {
		return errors.New("config: newrelic.accountId is required")
	}
	if c.NewRelic.UserKeyEnv == "" {
		c.NewRelic.UserKeyEnv = DefaultUserKeyEnv
	}
	if c.OutDir == "" {
		return errors.New("config: outDir is required")
	}
	return nil
}

// Parse decodes and validates a config from r.
func Parse(r io.Reader) (*Config, error) {
	var c Config
	if err := DecodeStrict(r, &c); err != nil {
		return nil, err
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Load reads and validates the config file at path.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	defer f.Close()
	return Parse(f)
}
