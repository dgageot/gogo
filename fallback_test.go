package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withForeignHooks swaps the package-level lookPath/run hooks for the
// duration of a test. Using package vars (rather than App fields) keeps the
// fallback feature isolated from the rest of the codebase.
func withForeignHooks(t *testing.T, lookPath func(string) (string, error), run func(ctx context.Context, name string, argv []string, dir string, app *App) error) {
	t.Helper()
	prevLook, prevRun := fallbackLookPath, fallbackRun
	fallbackLookPath = lookPath
	fallbackRun = run
	t.Cleanup(func() {
		fallbackLookPath = prevLook
		fallbackRun = prevRun
	})
}

type fakeRun struct {
	called bool
	name   string
	argv   []string
	dir    string
	err    error
}

func (f *fakeRun) run(_ context.Context, name string, argv []string, dir string, _ *App) error {
	f.called = true
	f.name, f.argv, f.dir = name, argv, dir
	return f.err
}

func allFound(string) (string, error)  { return "/usr/bin/stub", nil }
func noneFound(string) (string, error) { return "", exec.ErrNotFound }
func only(name string) func(string) (string, error) {
	return func(n string) (string, error) {
		if n == name {
			return "/usr/bin/" + n, nil
		}
		return "", exec.ErrNotFound
	}
}

func TestFallbackDelegatesArguments(t *testing.T) {
	for _, tc := range []struct {
		name     string
		file     string
		args     []string
		wantTool string
		wantArgs []string
	}{
		{name: "task", file: "Taskfile.yml", args: []string{"build"}, wantTool: "task", wantArgs: []string{"build"}},
		{name: "mise", file: "mise.toml", args: []string{"build"}, wantTool: "mise", wantArgs: []string{"run", "build"}},
		{
			name: "make passes trailing args without a separator", file: "Makefile", wantTool: "make",
			args: []string{"build", "FOO=bar", "--", "MODE=debug"}, wantArgs: []string{"build", "FOO=bar", "MODE=debug"},
		},
		{name: "foreign tool chooses its own default", file: "Taskfile.yml", wantTool: "task"},
		{
			name: "task forwards multiple tasks and CLI args", file: "Taskfile.yml", wantTool: "task",
			args: []string{"build", "test", "--", "-v", "x y"}, wantArgs: []string{"build", "test", "--", "-v", "x y"},
		},
		{name: "task list", file: "Taskfile.yml", args: []string{"--list"}, wantTool: "task", wantArgs: []string{"--list"}},
		{name: "mise list", file: "mise.toml", args: []string{"--list"}, wantTool: "mise", wantArgs: []string{"tasks", "ls"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, tc.file), "")
			fr := &fakeRun{}
			withForeignHooks(t, allFound, fr.run)

			app, _, _ := newTestApp(t, dir, tc.args...)
			require.NoError(t, app.Run(t.Context()))
			assert.Equal(t, tc.wantTool, fr.name)
			assert.Equal(t, tc.wantArgs, append([]string(nil), fr.argv...))
			assert.Equal(t, dir, fr.dir)
		})
	}
}

func TestFallbackTaskWinsOverMise(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mise.toml"), []byte("[tasks.build]\nrun='true'\n"), 0o644))

	fr := &fakeRun{}
	withForeignHooks(t, allFound, fr.run)

	app, _, _ := newTestApp(t, dir, "build")
	require.NoError(t, app.Run(t.Context()))
	assert.Equal(t, "task", fr.name)
}

func TestFallbackSkipsRunnerNotOnPath(t *testing.T) {
	// Both files exist but only `mise` is installed. We must skip the
	// uninstalled `task` runner instead of stopping at the first match.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mise.toml"), []byte("[tasks.build]\nrun='true'\n"), 0o644))

	fr := &fakeRun{}
	withForeignHooks(t, only("mise"), fr.run)

	app, _, _ := newTestApp(t, dir, "build")
	require.NoError(t, app.Run(t.Context()))
	assert.Equal(t, "mise", fr.name)
}

func TestFallbackDoesNotWalkUp(t *testing.T) {
	// A Taskfile in an ancestor directory must not be picked up: running
	// gogo inside an untrusted checkout must never execute someone else's
	// Taskfile/Makefile/mise.toml from a parent dir.
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))
	sub := filepath.Join(root, "a", "b")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	fr := &fakeRun{}
	withForeignHooks(t, allFound, fr.run)

	app, _, _ := newTestApp(t, sub, "build")
	err := app.Run(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no gogo.yaml")
	assert.False(t, fr.called, "must not invoke a foreign runner from a parent dir")
}

func TestFallbackBinaryMissingFallsThrough(t *testing.T) {
	// Taskfile present, `task` not installed, no other runner: the
	// regular "no gogo.yaml" error must still surface.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))

	fr := &fakeRun{}
	withForeignHooks(t, noneFound, fr.run)

	app, _, _ := newTestApp(t, dir, "build")
	err := app.Run(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no gogo.yaml")
	assert.False(t, fr.called)
}

func TestFallbackGogoYamlWins(t *testing.T) {
	// A real gogo.yaml short-circuits the fallback path entirely.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gogo.yaml"), []byte(`version: "1"
tasks:
  build:
    cmd: echo built
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))

	fr := &fakeRun{}
	withForeignHooks(t, allFound, fr.run)

	app, _, _ := newTestApp(t, dir, "--dry", "build")
	require.NoError(t, app.Run(t.Context()))
	assert.False(t, fr.called)
}

func TestFallbackListSkipsMakefile(t *testing.T) {
	// `make` has no native task listing, so `gogo --list` must surface
	// the original "no gogo.yaml" error rather than shelling out.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte("build:\n\t@true\n"), 0o644))

	fr := &fakeRun{}
	withForeignHooks(t, allFound, fr.run)

	app, _, _ := newTestApp(t, dir, "--list")
	err := app.Run(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no gogo.yaml")
	assert.False(t, fr.called)
}

func TestFallbackListGogoYamlWins(t *testing.T) {
	// A real gogo.yaml is listed by gogo itself even when a Taskfile
	// sits alongside it.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gogo.yaml"), []byte(`version: "1"
tasks:
  # Build the project
  build:
    cmd: go build
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))

	fr := &fakeRun{}
	withForeignHooks(t, allFound, fr.run)

	app, stdout, _ := newTestApp(t, dir, "--list")
	require.NoError(t, app.Run(t.Context()))
	assert.False(t, fr.called)
	assert.Contains(t, stdout.String(), "Build the project")
}

func TestFallbackPropagatesError(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'\n"), 0o644))

	want := errors.New("boom")
	fr := &fakeRun{err: want}
	withForeignHooks(t, allFound, fr.run)

	app, _, _ := newTestApp(t, dir, "build")
	require.ErrorIs(t, app.Run(t.Context()), want)
}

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

func TestFallbackDryRunNeverExecutes(t *testing.T) {
	for _, file := range []string{"Makefile", "Taskfile.yml", "mise.toml"} {
		t.Run(file, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte("unused"), 0o644))
			fr := &fakeRun{}
			withForeignHooks(t, allFound, fr.run)
			app, _, _ := newTestApp(t, dir, "--dry", "deploy")
			err := app.Run(t.Context())
			require.ErrorContains(t, err, "--dry is not supported when delegating to")
			assert.False(t, fr.called)
		})
	}
}

func TestFallbackPreservesConfigErrors(t *testing.T) {
	for _, config := range []string{"tasks: [", "includes: [missing]", "default: missing"} {
		t.Run(config, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "gogo.yaml"), []byte(config), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte("version: '3'"), 0o644))
			fr := &fakeRun{}
			withForeignHooks(t, allFound, fr.run)
			app, _, _ := newTestApp(t, dir, "build")
			require.Error(t, app.Run(t.Context()))
			assert.False(t, fr.called)
			app.Args = []string{"--list"}
			require.Error(t, app.Run(t.Context()))
			assert.False(t, fr.called)
		})
	}
}
