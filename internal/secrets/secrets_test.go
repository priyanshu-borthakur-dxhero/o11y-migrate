package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const val = "NRAK-SUPERSECRET"

func TestMasking(t *testing.T) {
	s := New(val)
	outs := []string{
		s.String(), s.GoString(),
		fmt.Sprint(s), fmt.Sprintf("%v", s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s),
		fmt.Sprintf("%s", s), fmt.Sprintf("%q", s), fmt.Sprintf("%x", s), fmt.Sprintf("%d", s),
		fmt.Sprintf("%v", &s), fmt.Sprintf("%+v", struct{ K Secret }{s}),
	}
	for _, o := range outs {
		if strings.Contains(o, val) {
			t.Fatalf("leaked secret in %q", o)
		}
		if !strings.Contains(o, "***") {
			t.Fatalf("expected mask in %q", o)
		}
	}
	b, err := json.Marshal(map[string]Secret{"k": s})
	if err != nil || strings.Contains(string(b), val) || !strings.Contains(string(b), "***") {
		t.Fatalf("json: %s %v", b, err)
	}
	if s.Reveal() != val {
		t.Fatal("Reveal broken")
	}
}

func TestEnvProvider(t *testing.T) {
	t.Setenv("O11Y_TEST_KEY", "  "+val+"\n")
	s, err := FromEnv("O11Y_TEST_KEY")
	if err != nil || s.Reveal() != val {
		t.Fatalf("%v %q", err, s.Reveal())
	}
	t.Setenv("O11Y_TEST_EMPTY", "")
	if _, err := FromEnv("O11Y_TEST_EMPTY"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestFileProvider(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte("\n"+val+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := FromFile(p)
	if err != nil || s.Reveal() != val {
		t.Fatalf("%v %q", err, s.Reveal())
	}
	if _, err := FromFile(p + ".missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestChain(t *testing.T) {
	t.Setenv("O11Y_TEST_CHAIN", val)
	s, err := Chain(EnvProvider{"O11Y_NOPE_NOT_SET"}, EnvProvider{"O11Y_TEST_CHAIN"})
	if err != nil || s.Reveal() != val {
		t.Fatalf("%v", err)
	}
}
