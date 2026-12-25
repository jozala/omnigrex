package github

import (
	"bytes"
	"context"
	"slices"
	"sync"
)

// contentCacheBytes bounds what contentCache keeps. The Workflow Definitions and Agent
// Profiles of a commit take a few hundred KiB at most.
const contentCacheBytes = 16 << 20

// contentCache keeps the files and the lists of files of a repository at a commit,
// which never change, for all reads of the provider (M9 slice U6). Reads ask it only
// at a commit that GitHub gave them just before as the head of the default branch, so
// whether the repository can be read, and what is on its default branch, is never
// answered from here. The zero value is empty.
type contentCache struct {
	mutex sync.Mutex
	kept  map[contentKey]*cachedContent
	// order are the keys whose content was read, the oldest first, and size is what
	// they take.
	order []contentKey
	size  int
}

// contentKey is one file, or the files directly in one directory.
type contentKey struct {
	repository   int64
	commit, path string
	directory    bool
}

// cachedContent is the content of a file, or the names in a directory. Both are read
// once, by the first who asks: ready is closed after that, and read is whether there
// is content then.
type cachedContent struct {
	ready chan struct{}
	read  bool
	file  []byte
	names []string
}

func (cache *contentCache) file(ctx context.Context, key contentKey, fetch func() ([]byte, error)) ([]byte, error) {
	content, err := cache.get(ctx, key, func() (cachedContent, bool, error) {
		file, err := fetch()
		return cachedContent{file: file}, true, err
	})
	return bytes.Clone(content.file), err
}

// names is file for a directory. An empty one is read again: GitHub may not have the
// files of a new commit everywhere yet.
func (cache *contentCache) names(ctx context.Context, key contentKey, fetch func() ([]string, error)) ([]string, error) {
	content, err := cache.get(ctx, key, func() (cachedContent, bool, error) {
		names, err := fetch()
		return cachedContent{names: names}, len(names) > 0, err
	})
	return slices.Clone(content.names), err
}

// get returns the content of key, which fetch reads unless it is kept. Whoever asks
// while another one reads it waits for that, and reads it alone if that failed. A
// failure is never kept, nor is content for which fetch says no.
func (cache *contentCache) get(ctx context.Context, key contentKey, fetch func() (cachedContent, bool, error)) (cachedContent, error) {
	cache.mutex.Lock()
	entry, found := cache.kept[key]
	if !found {
		if cache.kept == nil {
			cache.kept = map[contentKey]*cachedContent{}
		}
		entry = &cachedContent{ready: make(chan struct{})}
		cache.kept[key] = entry
	}
	cache.mutex.Unlock()
	if found {
		select {
		case <-entry.ready:
		case <-ctx.Done():
			return cachedContent{}, ctx.Err()
		}
		if entry.read {
			return *entry, nil
		}
		content, _, err := fetch()
		return content, err
	}
	defer close(entry.ready)
	defer func() {
		cache.mutex.Lock()
		defer cache.mutex.Unlock()
		if !entry.read {
			delete(cache.kept, key)
			return
		}
		cache.order = append(cache.order, key)
		cache.size += entry.size(key)
		for cache.size > contentCacheBytes {
			oldest := cache.order[0]
			cache.size -= cache.kept[oldest].size(oldest)
			delete(cache.kept, oldest)
			cache.order = cache.order[1:]
		}
	}()
	content, keep, err := fetch()
	if err != nil || !keep {
		return content, err
	}
	entry.file, entry.names, entry.read = content.file, content.names, true
	return content, nil
}

// size is about what the content of key takes in memory.
func (content *cachedContent) size(key contentKey) int {
	size := 256 + len(key.commit) + len(key.path) + len(content.file)
	for _, name := range content.names {
		size += 16 + len(name)
	}
	return size
}
