package api

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	feishuPreviewHeader = "X-GoPrint-Preview-ID"
	feishuPreviewTTL    = 10 * time.Minute
	feishuPreviewBytes  = 128 << 20
	feishuPreviewLimit  = 32
)

type feishuPreview struct {
	owner, url, path, filename string
	expires                    time.Time
	bytes                      int64
	timer                      *time.Timer
}

type feishuPreviewCache struct {
	sync.Mutex
	entries   map[string]feishuPreview
	bytes     int64
	lastSweep time.Time
}

var feishuPreviews = feishuPreviewCache{entries: make(map[string]feishuPreview)}

func (cache *feishuPreviewCache) retain(owner, url, source, filename string) string {
	if owner == "" {
		return ""
	}
	info, err := os.Stat(source)
	if err != nil || info.Size() > feishuPreviewBytes {
		return ""
	}
	id, err := randomToken(16)
	if err != nil {
		return ""
	}
	now := time.Now()
	cache.Lock()
	defer cache.Unlock()
	dir := filepath.Join(tempDir(), "feishu-preview-cache")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	if now.Sub(cache.lastSweep) >= time.Minute {
		// Files from a previous process have no in-memory expiry timer.
		files, _ := os.ReadDir(dir)
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".pdf") {
				continue
			}
			info, err := file.Info()
			if _, active := cache.entries[strings.TrimSuffix(file.Name(), ".pdf")]; !active &&
				err == nil && now.Sub(info.ModTime()) >= feishuPreviewTTL {
				_ = os.Remove(filepath.Join(dir, file.Name()))
			}
		}
		cache.lastSweep = now
	}
	path := filepath.Join(dir, id+".pdf")
	if err := os.Link(source, path); err != nil {
		return ""
	}
	for len(cache.entries) >= feishuPreviewLimit || cache.bytes+info.Size() > feishuPreviewBytes {
		var oldestID string
		var oldest time.Time
		for key, entry := range cache.entries {
			if oldestID == "" || entry.expires.Before(oldest) {
				oldestID, oldest = key, entry.expires
			}
		}
		cache.remove(oldestID)
	}
	timer := time.AfterFunc(feishuPreviewTTL, func() {
		cache.Lock()
		defer cache.Unlock()
		cache.remove(id)
	})
	cache.entries[id] = feishuPreview{owner, strings.TrimSpace(url), path, filename, now.Add(feishuPreviewTTL), info.Size(), timer}
	cache.bytes += info.Size()
	return id
}

func (cache *feishuPreviewCache) remove(id string) {
	if entry, ok := cache.entries[id]; ok {
		entry.timer.Stop()
		_ = os.Remove(entry.path)
		cache.bytes -= entry.bytes
		delete(cache.entries, id)
	}
}

// The print request owns its link, so cache expiration can run during printing.
func (cache *feishuPreviewCache) acquire(owner, url, id string) (path, filename string) {
	if owner == "" || id == "" {
		return "", ""
	}
	cache.Lock()
	defer cache.Unlock()
	entry, ok := cache.entries[id]
	if !ok || entry.owner != owner || entry.url != strings.TrimSpace(url) || !time.Now().Before(entry.expires) {
		return "", ""
	}
	name, err := randomToken(16)
	if err != nil {
		return "", ""
	}
	path = filepath.Join(tempDir(), "feishu-print-"+name+".pdf")
	if err := os.Link(entry.path, path); err != nil {
		return "", ""
	}
	return path, entry.filename
}
