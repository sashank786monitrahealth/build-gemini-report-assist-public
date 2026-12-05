// Package store is a small object store with generation preconditions,
// backed by a local folder or one prefix of a Cloud Storage bucket.
package store

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
)

var (
	ErrNotFound     = errors.New("object not found")
	ErrPrecondition = errors.New("object changed or already exists")
)

const (
	Any          int64 = -1 // write unconditionally
	MustNotExist int64 = 0  // create only
)

type Store interface {
	Get(ctx context.Context, name string) ([]byte, int64, error)
	Put(ctx context.Context, name, contentType string, data []byte, ifGeneration int64) error
	List(ctx context.Context, prefix string) ([]string, error)
}

func validName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || path.Clean(name) != name || strings.HasPrefix(name, "..") {
		return fmt.Errorf("invalid object name %q", name)
	}
	return nil
}

// Local stores objects as files. It is used for fixture mode and tests.
type Local struct {
	dir string
	mu  sync.Mutex
}

func NewLocal(dir string) *Local { return &Local{dir: dir} }

func generation(b []byte) int64 {
	h := fnv.New64a()
	h.Write(b)
	g := int64(h.Sum64() >> 1)
	if g == 0 {
		g = 1
	}
	return g
}

func (l *Local) file(name string) string { return filepath.Join(l.dir, filepath.FromSlash(name)) }

func (l *Local) Get(_ context.Context, name string) ([]byte, int64, error) {
	if err := validName(name); err != nil {
		return nil, 0, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := os.ReadFile(l.file(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	return b, generation(b), nil
}

func (l *Local) Put(_ context.Context, name, _ string, data []byte, ifGen int64) error {
	if err := validName(name); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.file(name)
	old, err := os.ReadFile(f)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if (ifGen == MustNotExist && exists) || (ifGen > 0 && (!exists || generation(old) != ifGen)) {
		return ErrPrecondition
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	tmp := f + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f)
}

func (l *Local) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(l.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || strings.HasSuffix(p, ".tmp") {
			return nil
		}
		rel, err := filepath.Rel(l.dir, p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); strings.HasPrefix(rel, prefix) {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// GCS stores objects under one prefix. Every name is joined to that prefix,
// so the app cannot address anything else in the bucket through this type.
type GCS struct {
	bucket *storage.BucketHandle
	prefix string
}

func NewGCS(ctx context.Context, bucket, prefix string) (*GCS, error) {
	c, err := storage.NewClient(ctx) // Application Default Credentials
	if err != nil {
		return nil, err
	}
	return &GCS{bucket: c.Bucket(bucket), prefix: prefix}, nil
}

func (g *GCS) Get(ctx context.Context, name string) ([]byte, int64, error) {
	if err := validName(name); err != nil {
		return nil, 0, err
	}
	r, err := g.bucket.Object(g.prefix + name).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	return b, r.Attrs.Generation, err
}

func (g *GCS) Put(ctx context.Context, name, contentType string, data []byte, ifGen int64) error {
	if err := validName(name); err != nil {
		return err
	}
	o := g.bucket.Object(g.prefix + name)
	switch {
	case ifGen == MustNotExist:
		o = o.If(storage.Conditions{DoesNotExist: true})
	case ifGen > 0:
		o = o.If(storage.Conditions{GenerationMatch: ifGen})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := o.NewWriter(ctx)
	w.ContentType = contentType
	if _, err := w.Write(data); err != nil {
		return err
	}
	err := w.Close()
	var ae *googleapi.Error
	if errors.As(err, &ae) && ae.Code == http.StatusPreconditionFailed {
		return ErrPrecondition
	}
	return err
}

func (g *GCS) List(ctx context.Context, prefix string) ([]string, error) {
	it := g.bucket.Objects(ctx, &storage.Query{Prefix: g.prefix + prefix})
	var out []string
	for {
		a, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if !strings.HasSuffix(a.Name, "/") {
			out = append(out, strings.TrimPrefix(a.Name, g.prefix))
		}
	}
}
