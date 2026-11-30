package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"goprint/config"
)

func TestFeishuPreviewLeaseIsBoundToOwnerAndURL(t *testing.T) {
	dir := t.TempDir()
	old := getConfig()
	SetConfig(&config.Config{Printing: config.PrintingConfig{TempDir: dir}})
	t.Cleanup(func() { SetConfig(old) })

	source := filepath.Join(dir, "source.pdf")
	if err := os.WriteFile(source, []byte("document"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := feishuPreviewCache{entries: make(map[string]feishuPreview)}
	id := cache.retain("owner", "https://example.feishu.cn/docx/same", source, "same.pdf")
	if id == "" {
		t.Fatal("preview was not retained")
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	for _, other := range []struct{ user, link string }{
		{"stranger", "https://example.feishu.cn/docx/same"},
		{"owner", "https://example.feishu.cn/docx/different"},
	} {
		if path, _ := cache.acquire(other.user, other.link, id); path != "" {
			t.Fatal("preview was shared with the wrong owner or document")
		}
	}
	lease, filename := cache.acquire("owner", "https://example.feishu.cn/docx/same", id)
	if lease == "" || filename != "same.pdf" {
		t.Fatalf("unexpected preview lease: %q, %q", lease, filename)
	}
	cache.Lock()
	entry := cache.entries[id]
	entry.expires = time.Now().Add(-time.Second)
	cache.entries[id] = entry
	cache.Unlock()
	if path, _ := cache.acquire("owner", "https://example.feishu.cn/docx/same", id); path != "" {
		t.Fatal("expired preview should fall back to export")
	}
	cache.Lock()
	cache.remove(id)
	cache.Unlock()
	if data, err := os.ReadFile(lease); err != nil || string(data) != "document" {
		t.Fatalf("eviction affected the print lease: %q, %v", data, err)
	}
}
