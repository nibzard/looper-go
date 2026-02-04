// Package plugin provides a plugin system for looper-go.
package plugin

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/log"
)

func TestLoadPluginsFromDirSkipsCorePlaceholders(t *testing.T) {
	tmpDir := t.TempDir()
	coreDir := filepath.Join(tmpDir, "claude")
	if err := os.MkdirAll(coreDir, 0755); err != nil {
		t.Fatalf("MkdirAll(coreDir) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "README.md"), []byte("placeholder"), 0644); err != nil {
		t.Fatalf("WriteFile(README.md) error = %v", err)
	}

	loader := &Loader{
		UserPluginsDir: tmpDir,
		LoadedPlugins:  make(map[string]*Plugin),
	}

	// Capture stderr to ensure no warnings are printed for core placeholders.
	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe() error = %v", err)
	}
	os.Stderr = w

	plugins, loadErr := loader.loadPluginsFromDir(tmpDir, ScopeUser)

	_ = w.Close()
	os.Stderr = oldStderr
	stderrData, _ := io.ReadAll(r)
	_ = r.Close()

	if loadErr != nil {
		t.Fatalf("loadPluginsFromDir() error = %v", loadErr)
	}
	if len(plugins) != 0 {
		t.Fatalf("expected 0 plugins, got %d", len(plugins))
	}
	if strings.TrimSpace(string(stderrData)) != "" {
		t.Fatalf("expected no warnings for core placeholders, got: %s", string(stderrData))
	}
}

func TestLoadPluginsFromDirLogsFailures(t *testing.T) {
	tmpDir := t.TempDir()
	badDir := filepath.Join(tmpDir, "bad-plugin")
	if err := os.MkdirAll(badDir, 0755); err != nil {
		t.Fatalf("MkdirAll(badDir) error = %v", err)
	}

	var buf bytes.Buffer
	logger := log.NewWithOptions(&buf, log.Options{
		Level:           log.WarnLevel,
		Formatter:       log.LogfmtFormatter,
		ReportTimestamp: false,
		ReportCaller:    false,
		Prefix:          "looper",
	})

	loader := &Loader{
		UserPluginsDir: tmpDir,
		LoadedPlugins:  make(map[string]*Plugin),
		Logger:         logger,
	}

	plugins, loadErr := loader.loadPluginsFromDir(tmpDir, ScopeUser)
	if loadErr != nil {
		t.Fatalf("loadPluginsFromDir() error = %v", loadErr)
	}
	if len(plugins) != 0 {
		t.Fatalf("expected 0 plugins, got %d", len(plugins))
	}

	output := buf.String()
	if strings.TrimSpace(output) == "" {
		t.Fatal("expected warning log output, got empty")
	}
	if !strings.Contains(output, "plugin=bad-plugin") && !strings.Contains(output, "plugin=\"bad-plugin\"") {
		t.Fatalf("expected log output to include plugin field, got: %s", output)
	}
	if !strings.Contains(output, "scope=user") && !strings.Contains(output, "scope=\"user\"") {
		t.Fatalf("expected log output to include scope field, got: %s", output)
	}
	if !strings.Contains(output, "path="+badDir) && !strings.Contains(output, "path=\""+badDir+"\"") {
		t.Fatalf("expected log output to include path field, got: %s", output)
	}
	if !strings.Contains(output, "error=") {
		t.Fatalf("expected log output to include error field, got: %s", output)
	}
}
