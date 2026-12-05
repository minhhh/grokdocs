package main

import "testing"

func TestExecuteRunsVersion(t *testing.T) {
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		logFormat = "text"
	})

	rootCmd.SetArgs([]string{"version", "--log-format", "json"})
	Execute()

	if logFormat != "json" {
		t.Errorf("expected the flag to be parsed, got %q", logFormat)
	}
}

func TestExecuteRunsHelp(t *testing.T) {
	t.Cleanup(func() { rootCmd.SetArgs(nil) })

	rootCmd.SetArgs([]string{"--help"})
	Execute()
}
