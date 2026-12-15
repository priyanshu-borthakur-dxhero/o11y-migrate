// Package secrets holds credentials in a type that cannot leak through
// logging, formatting or JSON encoding. The only way to read the value is an
// explicit Reveal call.
package secrets

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const mask = "***"

// Secret is a masked string. Printing it in any form yields "***".
type Secret struct {
	v string
}

// New wraps a value.
func New(v string) Secret { return Secret{v: v} }

// Reveal returns the underlying value. Use only at the point of sending it.
func (s Secret) Reveal() string { return s.v }

// IsEmpty reports whether no value is held.
func (s Secret) IsEmpty() bool { return s.v == "" }

func (s Secret) String() string   { return mask }
func (s Secret) GoString() string { return mask }

// MarshalJSON always emits the mask.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + mask + `"`), nil }

// MarshalText covers encoders that prefer text (yaml, toml, map keys).
func (s Secret) MarshalText() ([]byte, error) { return []byte(mask), nil }

// Format implements fmt.Formatter so every verb (%v %+v %#v %s %q %x ...)
// prints the mask and never the value.
func (s Secret) Format(f fmt.State, verb rune) {
	if verb == 'q' {
		_, _ = fmt.Fprintf(f, "%q", mask)
		return
	}
	_, _ = fmt.Fprint(f, mask)
}

// ErrNotFound is returned when a provider cannot supply a value.
var ErrNotFound = errors.New("secret not found")

// Provider yields a Secret from some backing store.
type Provider interface {
	Get() (Secret, error)
	// Describe names the source (never the value) for error messages.
	Describe() string
}

// EnvProvider reads an environment variable.
type EnvProvider struct{ Name string }

func (p EnvProvider) Describe() string { return "env " + p.Name }

func (p EnvProvider) Get() (Secret, error) {
	v := strings.TrimSpace(os.Getenv(p.Name))
	if v == "" {
		return Secret{}, fmt.Errorf("%w: environment variable %s is empty or unset", ErrNotFound, p.Name)
	}
	return New(v), nil
}

// FileProvider reads a file and trims surrounding whitespace.
type FileProvider struct{ Path string }

func (p FileProvider) Describe() string { return "file " + p.Path }

func (p FileProvider) Get() (Secret, error) {
	b, err := os.ReadFile(p.Path)
	if err != nil {
		return Secret{}, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return Secret{}, fmt.Errorf("%w: file %s is empty", ErrNotFound, p.Path)
	}
	return New(v), nil
}

// FromEnv is shorthand for EnvProvider{name}.Get().
func FromEnv(name string) (Secret, error) { return EnvProvider{Name: name}.Get() }

// FromFile is shorthand for FileProvider{path}.Get().
func FromFile(path string) (Secret, error) { return FileProvider{Path: path}.Get() }

// Chain returns the first provider that yields a value.
func Chain(ps ...Provider) (Secret, error) {
	var errs []string
	for _, p := range ps {
		s, err := p.Get()
		if err == nil {
			return s, nil
		}
		errs = append(errs, err.Error())
	}
	return Secret{}, fmt.Errorf("%w: %s", ErrNotFound, strings.Join(errs, "; "))
}
