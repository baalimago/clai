package asset_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/baalimago/clai/internal/asset"
)

// TestMemoryStore pins the ephemeral store: it keeps the AssetStorer contract
// in memory, and Path names no file.
func TestMemoryStore(t *testing.T) {
	store := asset.NewMemoryStore(nil)
	data := pngBytes(t, 7)
	ref, err := store.Put(data, "image/png")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if again, err := store.Put(data, "image/png"); err != nil || again != ref {
		t.Fatalf("second Put = %q, %v; want %q", again, err, ref)
	}
	img, err := store.Load(ref)
	if err != nil || string(img.Data) != string(data) || img.MIME != "image/png" {
		t.Fatalf("Load = %+v, %v", img, err)
	}
	if got, err := store.Resolve(ref[:6]); err != nil || got != ref {
		t.Fatalf("Resolve = %q, %v", got, err)
	}
	if _, err := store.Path(ref); !errors.Is(err, asset.ErrInMemory) {
		t.Fatalf("Path err = %v, want ErrInMemory", err)
	}
	other, err := store.Put(pngBytes(t, 9), "image/png")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if removed, err := store.Sweep(map[string]struct{}{ref: {}}); err != nil || removed != 1 {
		t.Fatalf("Sweep = %d, %v; want 1", removed, err)
	}
	for name, check := range map[string]error{
		"load swept":    loadErr(store, other),
		"path swept":    pathErr(store, other),
		"load bad ref":  loadErr(store, "nope.png"),
		"path bad ref":  pathErr(store, "nope.png"),
		"unknown":       resolveErr(store, "abcdef"),
		"bad handle":    resolveErr(store, "XYZ"),
		"unsupported":   putErr(store, data, "image/bmp"),
		"mime mismatch": putErr(store, data, "image/jpeg"),
	} {
		if check == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if !errors.Is(loadErr(store, other), asset.ErrAssetNotFound) || !errors.Is(resolveErr(store, "abcdef"), asset.ErrUnknownHandle) {
		t.Fatal("a missing asset must be ErrAssetNotFound and an unknown handle ErrUnknownHandle")
	}
}

func loadErr(s asset.AssetStorer, ref string) error {
	_, err := s.Load(ref)
	return err
}

func pathErr(s asset.AssetStorer, ref string) error {
	_, err := s.Path(ref)
	return err
}

func resolveErr(s asset.AssetStorer, handle string) error {
	_, err := s.Resolve(handle)
	return err
}

func putErr(s asset.AssetStorer, data []byte, mime string) error {
	_, err := s.Put(data, mime)
	return err
}

// TestMemoryStore_readsThroughToDisk pins an ephemeral run that continues a
// stored conversation: refs and handles of stored assets resolve and load
// from disk, the run's own assets stay in memory, and nothing is written.
func TestMemoryStore_readsThroughToDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "assets")
	disk := asset.NewStore(dir)
	stored, err := disk.Put(pngBytes(t, 1), "image/png")
	if err != nil {
		t.Fatalf("disk Put: %v", err)
	}
	store := asset.NewMemoryStore(disk)
	if img, err := store.Load(stored); err != nil || img.MIME != "image/png" {
		t.Fatalf("Load of a stored ref = %+v, %v", img, err)
	}
	if got, err := store.Resolve(stored[:6]); err != nil || got != stored {
		t.Fatalf("Resolve of a stored handle = %q, %v", got, err)
	}
	if path, err := store.Path(stored); err != nil || path != filepath.Join(dir, stored) {
		t.Fatalf("Path of a stored ref = %q, %v; want its file", path, err)
	}
	held, err := store.Put(pngBytes(t, 2), "image/png")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, err := store.Path(held); !errors.Is(err, asset.ErrInMemory) {
		t.Fatalf("Path of a held ref err = %v, want ErrInMemory", err)
	}
	if removed, err := store.Sweep(map[string]struct{}{}); err != nil || removed != 1 {
		t.Fatalf("Sweep = %d, %v; want the one held asset", removed, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != stored {
		t.Fatalf("disk holds %v (%v), want only the stored asset", entries, err)
	}
	if _, err := store.Load(stored); err != nil {
		t.Fatalf("Load after Sweep: %v, want the stored asset untouched", err)
	}
	if _, err := store.Resolve("ffffff"); !errors.Is(err, asset.ErrUnknownHandle) {
		t.Fatalf("Resolve of an unknown handle err = %v", err)
	}
}

// TestMemoryStore_ambiguousHandles pins Resolve over both stores: a handle
// that names a held and a stored asset is ambiguous, as is one the disk
// alone finds twice. The planted files only need ref-shaped names.
func TestMemoryStore_ambiguousHandles(t *testing.T) {
	dir := t.TempDir()
	store := asset.NewMemoryStore(asset.NewStore(dir))
	held, err := store.Put(pngBytes(t, 3), "image/png")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	plant := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatalf("plant: %v", err)
		}
	}
	twin := held[:6] + strings.Repeat("0", 58) + ".png"
	if twin == held {
		twin = held[:6] + strings.Repeat("1", 58) + ".png"
	}
	plant(twin)
	var ambiguous *asset.AmbiguousHandleError
	if _, err := store.Resolve(held[:6]); !errors.As(err, &ambiguous) || len(ambiguous.Refs) != 2 {
		t.Fatalf("Resolve of a held and a stored match err = %v, want both refs named", err)
	}
	plant("abcdef" + strings.Repeat("2", 58) + ".png")
	plant("abcdef" + strings.Repeat("3", 58) + ".png")
	if _, err := store.Resolve("abcdef"); !errors.As(err, &ambiguous) {
		t.Fatalf("Resolve of two stored matches err = %v, want ambiguous", err)
	}
}

// TestMemoryStore_copiesBytes pins that neither the caller's slice nor a
// loaded one aliases what the store holds.
func TestMemoryStore_copiesBytes(t *testing.T) {
	store := asset.NewMemoryStore(nil)
	data := pngBytes(t, 5)
	want := slices.Clone(data)
	ref, err := store.Put(data, "image/png")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	data[len(data)-1] ^= 0xff
	first, err := store.Load(ref)
	if err != nil || !slices.Equal(first.Data, want) {
		t.Fatalf("Load after the caller changed its slice = %v, want the bytes Put saw", err)
	}
	first.Data[0] ^= 0xff
	second, err := store.Load(ref)
	if err != nil || !slices.Equal(second.Data, want) {
		t.Fatalf("Load after a caller changed a loaded slice = %v, want the bytes Put saw", err)
	}
}

// TestMemoryStore_isSafeForConcurrentUse runs Put, Load, Resolve and Sweep in
// parallel; -race reports any unguarded access.
func TestMemoryStore_isSafeForConcurrentUse(t *testing.T) {
	store := asset.NewMemoryStore(asset.NewStore(t.TempDir()))
	var wg sync.WaitGroup
	for shade := range 8 {
		data := pngBytes(t, uint8(shade))
		wg.Go(func() {
			for range 20 {
				ref, err := store.Put(data, "image/png")
				if err != nil {
					t.Errorf("Put: %v", err)
					return
				}
				_, _ = store.Load(ref)
				_, _ = store.Resolve(ref[:6])
				_, _ = store.Sweep(map[string]struct{}{ref: {}})
			}
		})
	}
	wg.Wait()
}
