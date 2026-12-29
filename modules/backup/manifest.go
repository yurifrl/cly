package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
)

// The manifest is the local record of what each bucket already holds. Checking
// it instead of the bucket matters on cold storage classes, where one metadata
// read per file cost far more than storing the files.

type manifestEntry struct {
	Size  int64 `json:"size"`
	MTime int64 `json:"mtime,omitempty"` // unix seconds; 0 = unknown, compare size only
}

type manifest struct {
	mu      sync.Mutex
	path    string
	Objects map[string]manifestEntry `json:"objects"`
}

func manifestPath(bucket string) (string, error) {
	dir, err := gsyncStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "manifest-"+bucket+".json"), nil
}

// loadManifest reads the bucket's manifest. When there is none, it is rebuilt
// with rebuild (a bucket listing) and saved.
func loadManifest(path string, rebuild func() (map[string]manifestEntry, error)) (*manifest, error) {
	m := &manifest{path: path}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, m); err != nil {
			return nil, fmt.Errorf("corrupt manifest %s (delete it to rebuild): %w", path, err)
		}
	case errors.Is(err, fs.ErrNotExist):
		if m.Objects, err = rebuild(); err != nil {
			return nil, fmt.Errorf("rebuild manifest from bucket listing: %w", err)
		}
		if err := m.save(); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if m.Objects == nil {
		m.Objects = map[string]manifestEntry{}
	}
	return m, nil
}

// listBucket returns every object's size and mtime. It is billed per page of
// 1000 objects, not per object.
func listBucket(ctx context.Context, bkt *storage.BucketHandle) (map[string]manifestEntry, error) {
	out := map[string]manifestEntry{}
	it := bkt.Objects(ctx, nil)
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		mtime, _ := strconv.ParseInt(attrs.Metadata[mtimeKey], 10, 64)
		out[attrs.Name] = manifestEntry{Size: attrs.Size, MTime: mtime}
	}
}

// needsUpload reports whether the local file differs from what was recorded,
// comparing size and mtime (rsync-style).
func (m *manifest) needsUpload(name string, info fs.FileInfo) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.Objects[name]
	if !ok || e.Size != info.Size() {
		return true
	}
	return e.MTime != 0 && e.MTime != info.ModTime().Unix()
}

// record notes a successful upload. Failed uploads are never recorded, so the
// next run retries them.
func (m *manifest) record(name string, info fs.FileInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Objects[name] = manifestEntry{Size: info.Size(), MTime: info.ModTime().Unix()}
}

// save writes atomically, so an interrupted run cannot leave a partial file.
func (m *manifest) save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}
