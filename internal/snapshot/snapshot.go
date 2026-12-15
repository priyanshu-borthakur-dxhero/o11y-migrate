// Package snapshot persists a discovery run to disk:
//
//	<dir>/manifest.json        source, region, accountId, capturedAt, raw file list
//	<dir>/raw/<name>.json      raw API response pages, byte for byte
//	<dir>/inventory.json       the normalised model.Inventory
//
// Everything is written atomically. The manifest is written last (Finalize),
// so a directory without manifest.json is an incomplete capture.
package snapshot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"o11y-migrate/internal/fsutil"
	"o11y-migrate/internal/model"
)

const (
	ManifestFile  = "manifest.json"
	InventoryFile = "inventory.json"
	RawDir        = "raw"
)

// RawFile describes one raw page in the manifest.
type RawFile struct {
	Name   string `json:"name"` // file name under raw/, including .json
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

// Manifest is manifest.json.
type Manifest struct {
	Source     string    `json:"source"`
	Region     string    `json:"region,omitempty"`
	AccountID  int64     `json:"accountId"`
	CapturedAt time.Time `json:"capturedAt"`
	Raw        []RawFile `json:"raw"`
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// SafeName turns an arbitrary label into a file name stem that is safe on
// Windows and POSIX (no separators, no traversal).
func SafeName(s string) string {
	s = unsafeName.ReplaceAllString(s, "_")
	for len(s) > 0 && s[0] == '.' {
		s = s[1:]
	}
	if s == "" {
		s = "unnamed"
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// Writer accumulates a snapshot. Safe for concurrent use.
type Writer struct {
	dir string

	mu       sync.Mutex
	manifest Manifest
	raw      map[string]RawFile
}

// NewWriter prepares dir and returns a Writer. capturedAt is stored as UTC.
func NewWriter(dir, source, region string, accountID int64, capturedAt time.Time) (*Writer, error) {
	if dir == "" {
		return nil, errors.New("snapshot: empty directory")
	}
	if err := os.MkdirAll(filepath.Join(dir, RawDir), 0o755); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	return &Writer{
		dir: dir,
		manifest: Manifest{
			Source: source, Region: region, AccountID: accountID,
			CapturedAt: capturedAt.UTC(),
		},
		raw: map[string]RawFile{},
	}, nil
}

// Dir returns the snapshot directory.
func (w *Writer) Dir() string { return w.dir }

// WriteRaw stores one raw API page as raw/<SafeName(name)>.json and records
// its hash in the manifest. Writing the same name twice replaces the file.
func (w *Writer) WriteRaw(name string, data []byte) error {
	fn := SafeName(name) + ".json"
	if err := fsutil.WriteFileAtomic(filepath.Join(w.dir, RawDir, fn), data, 0o644); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	w.mu.Lock()
	w.raw[fn] = RawFile{Name: fn, SHA256: hex.EncodeToString(sum[:]), Bytes: len(data)}
	w.mu.Unlock()
	return nil
}

// WriteInventory stores inventory.json.
func (w *Writer) WriteInventory(inv *model.Inventory) error {
	b, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return fmt.Errorf("snapshot: marshal inventory: %w", err)
	}
	return fsutil.WriteFileAtomic(filepath.Join(w.dir, InventoryFile), append(b, '\n'), 0o644)
}

// Finalize writes manifest.json listing every raw file written so far.
func (w *Writer) Finalize() error {
	w.mu.Lock()
	m := w.manifest
	m.Raw = make([]RawFile, 0, len(w.raw))
	for _, r := range w.raw {
		m.Raw = append(m.Raw, r)
	}
	w.mu.Unlock()
	sort.Slice(m.Raw, func(i, j int) bool { return m.Raw[i].Name < m.Raw[j].Name })
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("snapshot: marshal manifest: %w", err)
	}
	return fsutil.WriteFileAtomic(filepath.Join(w.dir, ManifestFile), append(b, '\n'), 0o644)
}

// Snapshot is a snapshot read back from disk.
type Snapshot struct {
	Dir       string
	Manifest  Manifest
	Inventory *model.Inventory
}

// Read loads manifest and inventory from dir. Raw pages are loaded lazily with
// ReadRaw. It does not verify hashes; call Verify for that.
func Read(dir string) (*Snapshot, error) {
	var m Manifest
	if err := readJSON(filepath.Join(dir, ManifestFile), &m); err != nil {
		return nil, err
	}
	var inv model.Inventory
	if err := readJSON(filepath.Join(dir, InventoryFile), &inv); err != nil {
		return nil, err
	}
	return &Snapshot{Dir: dir, Manifest: m, Inventory: &inv}, nil
}

func readJSON(path string, out any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("snapshot: parse %s: %w", filepath.Base(path), err)
	}
	return nil
}

// ReadRaw returns the bytes of a raw page listed in the manifest (name as in
// RawFile.Name) and checks its sha256.
func (s *Snapshot) ReadRaw(name string) ([]byte, error) {
	var rf *RawFile
	for i := range s.Manifest.Raw {
		if s.Manifest.Raw[i].Name == name {
			rf = &s.Manifest.Raw[i]
			break
		}
	}
	if rf == nil {
		return nil, fmt.Errorf("snapshot: %q not in manifest", name)
	}
	b, err := os.ReadFile(filepath.Join(s.Dir, RawDir, filepath.Base(name)))
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != rf.SHA256 || len(b) != rf.Bytes {
		return nil, fmt.Errorf("snapshot: %s does not match manifest hash", name)
	}
	return b, nil
}

// Verify checks every raw file against the manifest.
func (s *Snapshot) Verify() error {
	for _, rf := range s.Manifest.Raw {
		if _, err := s.ReadRaw(rf.Name); err != nil {
			return err
		}
	}
	return nil
}
