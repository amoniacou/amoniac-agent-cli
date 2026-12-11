package main_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersion(t *testing.T) {
	buildDir := t.TempDir()
	builds := map[string]string{"": binary}
	binaryWith := func(t *testing.T, version string) string {
		if path, ok := builds[version]; ok {
			return path
		}
		dir, err := os.MkdirTemp(buildDir, "build-")
		require.NoError(t, err)
		path, err := buildBinary(dir, version)
		require.NoError(t, err)
		builds[version] = path
		return path
	}

	tests := []struct {
		name       string
		version    string
		args       []string
		wantCode   int
		wantStdout string
	}{
		{"prints the version", "v0.1.0", []string{"version"}, 0, "v0.1.0\n"},
		{"prints unknown without a version", "", []string{"version"}, 0, "unknown\n"},
		{"accepts an equal version", "v0.1.0", []string{"version", "--require", "v0.1.0"}, 0, ""},
		{"accepts a newer version", "v0.2.0", []string{"version", "--require", "v0.1.0"}, 0, ""},
		{"accepts an equal version with build metadata", "v0.1.0+dirty", []string{"version", "--require", "v0.1.0"}, 0, ""},
		{"refuses an older version", "v0.0.9", []string{"version", "--require", "v0.1.0"}, 1, ""},
		{"refuses an empty version", "", []string{"version", "--require", "v0.1.0"}, 1, ""},
		{"refuses a version without v", "0.1.0", []string{"version", "--require", "v0.1.0"}, 1, ""},
		{"refuses a required version without v", "v0.1.0", []string{"version", "--require", "0.1.0"}, 2, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := runBinary(t, binaryWith(t, tt.version), t.TempDir(), os.Environ(), "", tt.args...)
			assert.Equal(t, tt.wantCode, result.code, result.stderr)
			assert.Equal(t, tt.wantStdout, result.stdout)
		})
	}
}
