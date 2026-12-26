package storage

import (
	"os"
	"testing"
)

func TestResolveMountPointRequiresRealMount(t *testing.T) {
	dir := t.TempDir()
	if _, err := ResolveMountPoint(dir, false); err == nil {
		t.Fatal("expected a normal directory to be rejected as a mount point")
	}
	if _, err := ResolveMountPoint(dir, true); err != nil {
		t.Fatalf("expected test-mode directory to be accepted: %v", err)
	}
	if _, err := ResolveMountPoint(string(os.PathSeparator), true); err == nil {
		t.Fatal("expected filesystem root to be rejected")
	}
	if IsMountPoint(dir) {
		t.Fatal("temporary directory should not be detected as a mount point")
	}
}
