package asset

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/baalimago/clai/internal/diag"
)

// ErrInMemory marks an asset that a memory store holds: it has no file, so
// Path cannot name one.
var ErrInMemory = errors.New("image is kept in memory and has no file")

// memoryStore keeps the assets an ephemeral run stores in memory, and reads
// through to the stored assets of the conversations it continues
// (architecture/images.md). It never writes to disk.
type memoryStore struct {
	mu    sync.Mutex
	files map[string][]byte
	disk  AssetStorer
}

// NewMemoryStore returns a store that keeps every asset it is given in
// memory. Put writes to memory only. Load, Resolve and Path look in memory
// first, then in disk, whose Put and Sweep are never called; a nil disk
// holds nothing. Path fails with ErrInMemory for an asset held in memory,
// and Sweep removes from memory only.
func NewMemoryStore(disk AssetStorer) AssetStorer {
	return &memoryStore{files: map[string][]byte{}, disk: disk}
}

func (s *memoryStore) Put(data []byte, mime string) (string, error) {
	ref, err := refFor(data, mime)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[ref]; !ok {
		s.files[ref] = bytes.Clone(data)
	}
	return ref, nil
}

func (s *memoryStore) Load(ref string) (Image, error) {
	f, err := parseRef(ref)
	if err != nil {
		return Image{}, err
	}
	if data, held := s.held(ref); held {
		return Image{Data: data, MIME: f.mime}, nil
	}
	if s.disk != nil {
		return s.disk.Load(ref)
	}
	return Image{}, diag.Errorf("%w: %s", ErrAssetNotFound, ref)
}

func (s *memoryStore) Path(ref string) (string, error) {
	if _, err := parseRef(ref); err != nil {
		return "", err
	}
	if _, held := s.held(ref); held {
		return "", diag.Errorf("%w: %s", ErrInMemory, ref)
	}
	if s.disk != nil {
		return s.disk.Path(ref)
	}
	return "", diag.Errorf("%w: %s", ErrAssetNotFound, ref)
}

// Resolve matches handle against the refs held in memory and the one disk
// resolves it to, so a handle that names both a held and a stored asset is
// ambiguous.
func (s *memoryStore) Resolve(handle string) (string, error) {
	if err := checkHandle(handle); err != nil {
		return "", err
	}
	s.mu.Lock()
	refs := slices.Sorted(maps.Keys(s.files))
	s.mu.Unlock()
	if s.disk != nil {
		stored, err := s.disk.Resolve(handle)
		if _, ambiguous := errors.AsType[*AmbiguousHandleError](err); ambiguous {
			return "", err
		}
		if err != nil && !errors.Is(err, ErrUnknownHandle) {
			return "", err
		}
		if err == nil && !slices.Contains(refs, stored) {
			refs = append(refs, stored)
			slices.Sort(refs)
		}
	}
	return matchHandle(handle, refs)
}

func (s *memoryStore) Sweep(live map[string]struct{}) (SweepCount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed SweepCount
	for ref := range s.files {
		if _, ok := live[ref]; !ok {
			delete(s.files, ref)
			removed++
		}
	}
	return removed, nil
}

// held returns a copy of the bytes held under ref, so no caller can alter
// what the store holds.
func (s *memoryStore) held(ref string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[ref]
	if !ok {
		return nil, false
	}
	return bytes.Clone(data), true
}
