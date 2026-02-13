package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHasPathTraversalSegment(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		expected bool
	}{
		{name: "safe file", path: "file.txt", expected: false},
		{name: "safe nested", path: filepath.Join("nested", "file.txt"), expected: false},
		{name: "dot dot segment", path: "../secret", expected: true},
		{name: "explicit parent segment", path: "nested/../secret", expected: true},
		{name: "dot-dot file name", path: "plugin..toml", expected: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := hasPathTraversalSegment(tt.path)
			if got != tt.expected {
				t.Fatalf("hasPathTraversalSegment(%q) = %v, want %v", tt.path, got, tt.expected)
			}
		})
	}
}

func TestCopyPluginDirAllowsDotFileNamesAndNormalizedPaths(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		sourceName string
		populate   func(string) error
		checks     []string
	}{
		{
			name:       "absolute path with dot file names",
			sourceName: "source-absolute",
			populate: func(path string) error {
				if err := os.MkdirAll(path, 0755); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(path, "plugin..toml"), []byte("x"), 0644); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(path, "dot.name"), []byte("y"), 0644); err != nil {
					return err
				}
				return os.MkdirAll(filepath.Join(path, "nested..dir"), 0755)
			},
			checks: []string{
				"plugin..toml",
				"dot.name",
				"nested..dir",
			},
		},
		{
			name:       "normalized source path",
			sourceName: filepath.Join("source-nested", "..", "source-nested"),
			populate: func(path string) error {
				if err := os.MkdirAll(path, 0755); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(path, "README.md"), []byte("y"), 0644); err != nil {
					return err
				}
				return nil
			},
			checks: []string{
				"README.md",
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			base := tmp
			source := filepath.Join(base, tc.sourceName)

			if err := tc.populate(source); err != nil {
				t.Fatalf("populate() = %v", err)
			}

			cmd := &PluginInstallCommand{}
			target := filepath.Join(tmp, "installed-plugin")
			if err := cmd.copyPluginDir(source, target); err != nil {
				t.Fatalf("copyPluginDir() = %v", err)
			}

			for _, check := range tc.checks {
				_, err := os.Stat(filepath.Join(target, check))
				if err != nil {
					t.Fatalf("expected %q to exist in copied tree: %v", check, err)
				}
			}
		})
	}
}
