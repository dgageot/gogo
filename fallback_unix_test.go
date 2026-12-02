//go:build darwin || linux

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The foreign runner is a shell script, which only Unix can execute.
func TestFallbackRunsExternalCommand(t *testing.T) {
	dir := t.TempDir()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	writeFile(t, filepath.Join(dir, "Taskfile.yml"), "version: '3'\n")
	writeFile(t, filepath.Join(dir, "marker"), "workspace\n")
	tool := filepath.Join(bin, "task")
	require.NoError(t, os.WriteFile(tool, []byte(`#!/bin/sh
read -r workspace < marker || exit 2
printf '%s\n' "$workspace" >&2
printf '<%s>\n' "$@"
if [ "$1" = fail ]; then exit 7; fi
`), 0o755))

	app, stdout, stderr := newTestApp(t, dir, "build", "--", "two words")
	require.NoError(t, app.Run(t.Context()))
	assert.Equal(t, "<build>\n<-->\n<two words>\n", stdout.String())
	assert.Equal(t, "workspace\n", stderr.String())

	app, _, _ = newTestApp(t, dir, "fail")
	err := app.Run(t.Context())
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "expected a wrapped process exit error, got %v", err)
	assert.Equal(t, 7, exitErr.ExitCode())
	assert.ErrorContains(t, err, "task:")
}
