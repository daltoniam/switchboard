package diagram

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound reports a diagram ID with no stored record.
var ErrNotFound = errors.New("diagram not found")

// Store keeps rendered diagrams on disk. Each diagram is a PNG plus a JSON
// metadata file named by the diagram's ID.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore returns a Store rooted at dir. The directory is created on first
// write.
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// DefaultDir returns ~/.config/switchboard/diagrams.
func DefaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "switchboard", "diagrams")
	}
	return filepath.Join(home, ".config", "switchboard", "diagrams")
}

// Dir returns the directory diagrams are stored in.
func (s *Store) Dir() string { return s.dir }

// NewID returns a new time-ordered diagram ID.
func NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("diagram: new id: %w", err)
	}
	return id.String(), nil
}

func validID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func (s *Store) pngPath(id string) string  { return filepath.Join(s.dir, id+".png") }
func (s *Store) metaPath(id string) string { return filepath.Join(s.dir, id+".json") }

// Save writes a diagram's PNG and metadata and returns the PNG's path.
func (s *Store) Save(rec Record, png []byte) (string, error) {
	if !validID(rec.ID) {
		return "", fmt.Errorf("diagram: invalid id %q", rec.ID)
	}
	meta, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", fmt.Errorf("diagram: encode metadata: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return "", fmt.Errorf("diagram: create store: %w", err)
	}
	path := s.pngPath(rec.ID)
	for _, destination := range []string{path, s.metaPath(rec.ID)} {
		if _, err := os.Lstat(destination); err == nil {
			return "", fmt.Errorf("diagram: ID %s already exists: %w", rec.ID, fs.ErrExist)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("diagram: check destination: %w", err)
		}
	}
	if err := writeFileAtomic(path, png); err != nil {
		return "", err
	}
	if err := writeFileAtomic(s.metaPath(rec.ID), meta); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("diagram: write %s: %w", filepath.Base(path), err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("diagram: write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("diagram: write %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = os.Remove(tmpName) }()
	if err := os.Link(tmpName, path); err != nil {
		return fmt.Errorf("diagram: write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// Get returns the metadata for one diagram.
func (s *Store) Get(id string) (Record, error) {
	if !validID(id) {
		return Record{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readMeta(id)
}

func (s *Store) readMeta(id string) (Record, error) {
	data, err := os.ReadFile(s.metaPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("diagram: read %s: %w", id, err)
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return Record{}, fmt.Errorf("diagram: decode %s: %w", id, err)
	}
	if rec.ID != id || !validID(rec.ID) {
		return Record{}, fmt.Errorf("diagram: metadata ID does not match filename %s", id)
	}
	return rec, nil
}

// PNGPath returns the path of a stored diagram's PNG.
func (s *Store) PNGPath(id string) (string, error) {
	if !validID(id) {
		return "", ErrNotFound
	}
	path := s.pngPath(id)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("diagram: stat %s: %w", id, err)
	}
	return path, nil
}

// List returns all stored diagrams, newest first. Unreadable metadata files
// are skipped.
func (s *Store) List() ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *Store) listLocked() ([]Record, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("diagram: list: %w", err)
	}
	var out []Record
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || entry.IsDir() || !validID(id) {
			continue
		}
		rec, err := s.readMeta(id)
		if err != nil {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// Delete removes one diagram.
func (s *Store) Delete(id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteLocked(id)
}

func (s *Store) deleteLocked(id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	pngErr := os.Remove(s.pngPath(id))
	if pngErr != nil && !errors.Is(pngErr, fs.ErrNotExist) {
		return fmt.Errorf("diagram: delete PNG %s: %w", id, pngErr)
	}
	metaErr := os.Remove(s.metaPath(id))
	if errors.Is(metaErr, fs.ErrNotExist) && errors.Is(pngErr, fs.ErrNotExist) {
		return ErrNotFound
	}
	if metaErr != nil && !errors.Is(metaErr, fs.ErrNotExist) {
		return fmt.Errorf("diagram: delete metadata %s: %w", id, metaErr)
	}
	return nil
}

// PruneBefore deletes diagrams created before cutoff and returns how many
// were removed.
func (s *Store) PruneBefore(cutoff time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.listLocked()
	if err != nil {
		return 0, err
	}
	removed := 0
	var errs []error
	for _, rec := range records {
		if !rec.CreatedAt.Before(cutoff) {
			continue
		}
		if err := s.deleteLocked(rec.ID); err != nil && !errors.Is(err, ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
