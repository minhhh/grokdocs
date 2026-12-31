package ingest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/minhhh/grokdocs/internal/project"
)

func TestExtractStatMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.md")
	if err := os.WriteFile(path, []byte("hello"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}

	meta, ok := extractStatMetadata(info)
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if !ok {
			t.Fatalf("expected extractStatMetadata ok=true on %s", runtime.GOOS)
		}
		if meta.MtimeNs == 0 {
			t.Error("expected non-zero MtimeNs")
		}
		if meta.CtimeNs == 0 {
			t.Error("expected non-zero CtimeNs")
		}
		if meta.Inode == 0 && meta.Device == 0 {
			t.Error("expected non-zero Inode or Device")
		}
	}

	if _, ok := extractStatMetadata(nil); ok {
		t.Error("expected extractStatMetadata(nil) to return ok=false")
	}
}

func TestHasUsableStatMetadata(t *testing.T) {
	tests := []struct {
		name   string
		record *project.FileRecord
		want   bool
	}{
		{name: "nil record", record: nil, want: false},
		{name: "zero inode and device", record: &project.FileRecord{MtimeNs: 1, CtimeNs: 1}, want: false},
		{name: "non-zero inode", record: &project.FileRecord{Inode: 42}, want: true},
		{name: "non-zero device", record: &project.FileRecord{Device: 7}, want: true},
		{name: "both non-zero", record: &project.FileRecord{Inode: 42, Device: 7}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasUsableStatMetadata(tt.record); got != tt.want {
				t.Errorf("hasUsableStatMetadata() = %v, want %v", got, tt.want)
			}
		})
	}
}
