package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/minhhh/grokdocs/internal/project"
)

func TestRunInitCreatesConfig(t *testing.T) {
	root := t.TempDir()

	if err := runInit(root); err != nil {
		t.Fatalf("runInit failed: %v", err)
	}

	configPath := filepath.Join(root, project.ConfigDirName, project.ConfigFileName)
	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("expected config at %s: %v", configPath, err)
	}
}

func TestRunInitOnInitializedProject(t *testing.T) {
	root := t.TempDir()

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := proj.Init(); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(proj.ConfigDir, project.ConfigFileName)
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := runInit(root); err != nil {
		t.Fatalf("runInit on an initialized project failed: %v", err)
	}

	after, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("runInit rewrote an existing config")
	}
}

func TestRunInitEmptyDirUsesWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) })

	if err := runInit(""); err != nil {
		t.Fatalf("runInit with an empty dir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, project.ConfigDirName)); err != nil {
		t.Errorf("expected .grokdocs in the working directory: %v", err)
	}
}

func TestRunInitFailsOnMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	if err := runInit(root); err == nil {
		t.Fatal("expected an error for a missing project root")
	}
}
