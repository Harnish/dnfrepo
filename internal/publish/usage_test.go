package publish

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiskUsageCountsHardlinksOnce(t *testing.T) {
	root := t.TempDir()
	dev, prod := filepath.Join(root, "dev"), filepath.Join(root, "prod")
	for _, d := range []string{dev, filepath.Join(dev, "repodata"), prod} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(dev, "a.rpm"), make([]byte, 100), 0o644)
	os.WriteFile(filepath.Join(dev, "repodata", "repomd.xml"), make([]byte, 10), 0o644)
	os.WriteFile(filepath.Join(dev, "b.rpm"), make([]byte, 30), 0o644)
	if err := os.Link(filepath.Join(dev, "a.rpm"), filepath.Join(prod, "a.rpm")); err != nil {
		t.Fatal(err)
	}
	per, total, err := DiskUsage(map[string]string{"dev": dev, "prod": prod, "gone": filepath.Join(root, "missing")})
	if err != nil {
		t.Fatal(err)
	}
	if got := per["dev"]; got.Bytes != 140 || got.Deduped != 100 {
		t.Errorf("dev = %+v", got)
	}
	if got := per["prod"]; got.Bytes != 100 || got.Deduped != 100 {
		t.Errorf("prod = %+v", got)
	}
	if got := per["gone"]; got.Bytes != 0 {
		t.Errorf("missing dir = %+v", got)
	}
	if total.Bytes != 240 || total.Disk != 140 {
		t.Errorf("total = %+v", total)
	}
}
