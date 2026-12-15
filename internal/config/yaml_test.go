package config

import (
	"strings"
	"testing"
)

func TestParseOK(t *testing.T) {
	c, err := Parse(strings.NewReader("newrelic:\n  region: eu\n  accountId: 42\noutDir: out\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.NewRelic.Region != "EU" || c.NewRelic.AccountID != 42 || c.NewRelic.UserKeyEnv != "NEW_RELIC_USER_KEY" || c.OutDir != "out" {
		t.Fatalf("%+v", c)
	}
}

func TestStrictRejectsUnknownKeys(t *testing.T) {
	for _, doc := range []string{
		"newrelic:\n  region: US\n  accountId: 1\n  userKey: abc\noutDir: o\n",
		"newrelic:\n  region: US\n  accountId: 1\noutdir: o\nextra: 1\n",
	} {
		if _, err := Parse(strings.NewReader(doc)); err == nil {
			t.Fatalf("expected error for %q", doc)
		}
	}
}

func TestValidate(t *testing.T) {
	for _, doc := range []string{
		"newrelic:\n  region: APAC\n  accountId: 1\noutDir: o\n",
		"newrelic:\n  region: US\noutDir: o\n",
		"newrelic:\n  region: US\n  accountId: 1\n",
	} {
		if _, err := Parse(strings.NewReader(doc)); err == nil {
			t.Fatalf("expected error for %q", doc)
		}
	}
}

func TestDecodeStrictEmpty(t *testing.T) {
	var c Config
	if err := DecodeStrict(strings.NewReader(""), &c); err != nil {
		t.Fatal(err)
	}
}
