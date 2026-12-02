package taskfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollectSourcesPreservesPerTaskDir(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	writeFiles(t, dir, map[string]string{
		"main.go":    "package main",
		"sub/lib.go": "package lib",
	})

	tf := &Config{
		Dir: dir,
		Tasks: map[string]Task{
			"build": {
				Sources: StringList{"*.go"},
				Deps:    []Dep{{Task: "lib"}},
				Cmds:    []Cmd{{Cmd: "go build"}},
			},
			"lib": {
				Dir:     "sub",
				Sources: StringList{"*.go"},
				Cmds:    []Cmd{{Cmd: "go build ./lib"}},
			},
		},
		DotenvVars: make(map[string]string),
	}

	runner := newTestRunner(t, tf, dir)
	sources := runner.collectSources("build", make(map[string]struct{}))

	require.Len(t, sources, 2)
	assert.Equal(t, dir, sources[0].Dir)
	assert.Equal(t, []string{"*.go"}, sources[0].Patterns)
	assert.Equal(t, subDir, sources[1].Dir)
	assert.Equal(t, []string{"*.go"}, sources[1].Patterns)
}

func TestCollectSourcesNoDeps(t *testing.T) {
	dir := t.TempDir()

	tf := &Config{
		Dir: dir,
		Tasks: map[string]Task{
			"build": {
				Sources: StringList{"*.go"},
				Cmds:    []Cmd{{Cmd: "go build"}},
			},
		},
		DotenvVars: make(map[string]string),
	}

	runner := newTestRunner(t, tf, dir)
	sources := runner.collectSources("build", make(map[string]struct{}))

	require.Len(t, sources, 1)
	assert.Equal(t, dir, sources[0].Dir)
	assert.Equal(t, []string{"*.go"}, sources[0].Patterns)
}

func TestCollectSourcesUnknownTask(t *testing.T) {
	dir := t.TempDir()
	tf := &Config{
		Dir:        dir,
		Tasks:      map[string]Task{},
		DotenvVars: make(map[string]string),
	}

	runner := newTestRunner(t, tf, dir)
	sources := runner.collectSources("missing", make(map[string]struct{}))
	assert.Empty(t, sources)
}

func TestMultiSourcesChecksumDetectsDepDirChanges(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	writeFiles(t, dir, map[string]string{
		"main.go":    "package main",
		"sub/lib.go": "package lib",
	})

	groups := []dirPatterns{
		{Dir: dir, Patterns: []string{"*.go"}},
		{Dir: subDir, Patterns: []string{"*.go"}},
	}

	sum1, err := multiSourcesChecksum(groups)
	require.NoError(t, err)

	// Change only the file in the subdirectory
	writeFiles(t, dir, map[string]string{"sub/lib.go": "package lib // changed"})

	sum2, err := multiSourcesChecksum(groups)
	require.NoError(t, err)
	assert.NotEqual(t, sum1, sum2, "checksum should change when dep subdirectory file changes")
}

func TestDistinctGroupsKeepsFirstOccurrenceOfSharedSources(t *testing.T) {
	shared := dirPatterns{Dir: "/src", Patterns: []string{"**/*.go", "go.mod"}}
	tools := dirPatterns{Dir: "/src/tools", Patterns: []string{"**/*.go", "go.mod"}}

	got := distinctGroups([]dirPatterns{shared, tools, shared, shared})

	assert.Equal(t, []dirPatterns{shared, tools}, got)
}

func TestDistinctGroupsKeepsLookalikeGroupsApart(t *testing.T) {
	// None of these are the same source set, however their dir and patterns
	// are glued together.
	groups := []dirPatterns{
		{Dir: "/a", Patterns: []string{"b", "c"}},
		{Dir: "/a", Patterns: []string{"b c"}},
		{Dir: "/a", Patterns: []string{`b" "c`}},
		{Dir: "/a", Patterns: []string{"b\x00c"}},
		{Dir: "/a b", Patterns: []string{"c"}},
		{Dir: "/a", Patterns: []string{"c", "b"}},
		{Dir: "/a", Patterns: nil},
		{Dir: "/a", Patterns: []string{""}},
	}

	assert.Equal(t, groups, distinctGroups(groups))
}

func TestWatchedGroupsListSourcesSharedByDepsOnce(t *testing.T) {
	// dev, build and test watch the same files from the same dir; lib
	// watches its own.
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"dev":   {Sources: StringList{"go"}, Deps: []Dep{{Task: "build"}, {Task: "lib"}, {Task: "test"}}},
		"build": {Sources: StringList{"go"}},
		"lib":   {Dir: "lib", Sources: StringList{"go"}},
		"test":  {Sources: StringList{"go"}},
	}}, dir)
	goSources := []string{"**/*.go", "go.mod", "go.sum"}

	got := r.watchedGroups("dev")

	assert.Equal(t, []dirPatterns{
		{Dir: dir, Patterns: goSources},
		{Dir: filepath.Join(dir, "lib"), Patterns: goSources},
	}, got)
}

func TestWatchDetectsEditToSourcesSharedByDeps(t *testing.T) {
	// dev, build and test all watch the same files. Polling them as a single
	// group must still notice an edit.
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"input.txt": "original"})
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"dev":   {Sources: StringList{"*.txt"}, Deps: []Dep{{Task: "build"}, {Task: "test"}}},
		"build": {Sources: StringList{"*.txt"}, Cmds: []Cmd{{Cmd: "build"}}},
		"test":  {Sources: StringList{"*.txt"}},
	}}, dir)

	assert.Equal(t, []string{"build", "build"}, watchWithEdit(t, r, "dev", filepath.Join(dir, "input.txt")))
}

func TestWatchStopsOnContextCancel(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"main.go": "package main"})

	tf := &Config{
		Dir: dir,
		Tasks: map[string]Task{
			"build": {
				Sources: StringList{"*.go"},
				Cmds:    []Cmd{{Cmd: "go build"}},
			},
		},
		DotenvVars: make(map[string]string),
	}

	runner := newTestRunner(t, tf, dir)
	captureExecs(runner)

	ctx, cancel := context.WithCancel(t.Context())
	cancel() // cancel immediately

	err := runner.Watch(ctx, "build", "", 50*time.Millisecond)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestWatchNoSourcesInDeps(t *testing.T) {
	dir := t.TempDir()
	tf := &Config{
		Dir: dir,
		Tasks: map[string]Task{
			"build": {
				Deps: []Dep{{Task: "clean"}},
				Cmds: []Cmd{{Cmd: "go build"}},
			},
			"clean": {
				Cmds: []Cmd{{Cmd: "rm -rf bin"}},
			},
		},
		DotenvVars: make(map[string]string),
	}

	runner := newTestRunner(t, tf, dir)
	err := runner.Watch(t.Context(), "build", "", time.Second)
	require.EqualError(t, err, `task "build" has no sources, cannot watch`)
}

func TestWatchRetriesAfterRunErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"input.txt": "original"})
		runner := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
			"build": {Sources: StringList{"input.txt"}, Cmds: []Cmd{{Cmd: "build"}}},
		}}, dir)
		var stderr strings.Builder
		runner.IO.Stderr = &stderr
		calls := 0
		runner.ShellRunner = &fakeShellRunner{runFunc: func(ShellCommand) error {
			calls++
			switch calls {
			case 1:
				writeFiles(t, dir, map[string]string{"input.txt": "first edit"})
				return errors.New("initial build failed")
			case 2:
				writeFiles(t, dir, map[string]string{"input.txt": "second edit"})
				return errors.New("rebuild failed")
			default:
				return nil
			}
		}}

		// Allow more polls than edits to also check that unchanged files don't trigger a retry.
		ctx, cancel := context.WithTimeout(t.Context(), 5*minWatchInterval)
		defer cancel()
		require.ErrorIs(t, runner.Watch(ctx, "build", "", minWatchInterval), context.DeadlineExceeded)
		assert.Equal(t, 3, calls)
		assert.Equal(t, 2, strings.Count(stderr.String(), "sources changed, re-running"))
		assert.Contains(t, stderr.String(), `task "build": initial build failed`)
		assert.Contains(t, stderr.String(), `task "build": rebuild failed`)
	})
}

func TestWatchRejectsInvalidSourceGlob(t *testing.T) {
	dir := t.TempDir()
	runner := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"build": {Sources: StringList{"[invalid"}, Cmds: []Cmd{{Cmd: "build"}}},
	}}, dir)
	// A forced task skips its own source check, so only Watch's snapshot
	// can reject the glob before the command runs.
	runner.Force = true
	execs := captureExecs(runner)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), minWatchInterval)
		defer cancel()

		err := runner.Watch(ctx, "build", "", minWatchInterval)
		require.ErrorIs(t, err, filepath.ErrBadPattern)
		require.ErrorContains(t, err, "computing sources checksum")
		assert.Empty(t, *execs)
	})
}

func TestWatchDetectsEditDuringInitialBuild(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"input.txt": "original"})
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"build": {Sources: StringList{"*.txt"}, Cmds: []Cmd{{Cmd: "build"}}},
	}}, dir)

	assert.Equal(t, []string{"build", "build"}, watchWithEdit(t, r, "build", filepath.Join(dir, "input.txt")))
}

func TestWatchCollectsResolvedDependencySources(t *testing.T) {
	for _, dep := range []string{"api", "api:bui", "api:alias"} {
		t.Run(dep, func(t *testing.T) {
			dir := t.TempDir()
			r := newTestRunner(t, &Config{
				Dir:               dir,
				NamespaceDefaults: map[string]string{"api": "api:build"},
				Tasks: map[string]Task{
					"dev":       {Deps: []Dep{{Task: dep}}},
					"api:build": {Sources: StringList{"*.go"}, Aliases: StringList{"api:alias"}},
				},
			}, dir)
			groups := r.collectSources("dev", make(map[string]struct{}))
			require.Len(t, groups, 1)
			assert.Equal(t, []string{"*.go"}, groups[0].Patterns)
		})
	}
}

func TestWatchChecksumDetectsMovingFileBetweenGroups(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a/input.txt": "same"})
	groups := []dirPatterns{
		{Dir: filepath.Join(dir, "a"), Patterns: []string{"*.txt"}},
		{Dir: filepath.Join(dir, "b"), Patterns: []string{"*.txt"}},
	}
	before, err := multiSourcesChecksum(groups)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "b"), 0o755))
	require.NoError(t, os.Rename(filepath.Join(dir, "a", "input.txt"), filepath.Join(dir, "b", "input.txt")))
	after, err := multiSourcesChecksum(groups)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
	unchanged, err := multiSourcesChecksum(groups)
	require.NoError(t, err)
	assert.Equal(t, after, unchanged)
}

func TestWatchDetectsAbsoluteRecursiveSources(t *testing.T) {
	dir := t.TempDir()
	sources := t.TempDir()
	writeFiles(t, sources, map[string]string{"sub/input.txt": "original"})
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"build": {Sources: StringList{filepath.Join(sources, "**", "*.txt")}, Cmds: []Cmd{{Cmd: "build"}}},
	}}, dir)

	assert.Equal(t, []string{"build", "build"}, watchWithEdit(t, r, "build", filepath.Join(sources, "sub", "input.txt")))
}

func TestWatchPreservesExplicitRootTaskFromIncludedProject(t *testing.T) {
	dir := t.TempDir()
	childDir := filepath.Join(dir, "child")
	writeFiles(t, dir, map[string]string{"input.txt": "original", "child/.keep": ""})
	runner := newTestRunner(t, &Config{
		Dir:           dir,
		Namespaces:    map[string]string{childDir: "child"},
		NamespaceDirs: map[string]string{"child": childDir},
		Tasks: map[string]Task{
			"build":       {Sources: StringList{"input.txt"}, Cmds: []Cmd{{Cmd: "root-build"}}},
			"child:build": {Dir: childDir, Sources: StringList{"missing.txt"}, Cmds: []Cmd{{Cmd: "child-build"}}},
		},
	}, childDir)
	runner.PreferCwdNamespace = true

	rootTask := filepath.Base(dir) + ":build"
	assert.Equal(t, []string{"build", "build"}, watchWithEdit(t, runner, rootTask, filepath.Join(dir, "input.txt")))
}

// watchWithEdit edits a source during the first command and stops on the rerun.
func watchWithEdit(t *testing.T, r *Runner, name, source string) []string {
	t.Helper()
	var tasks []string
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*minWatchInterval)
		defer cancel()
		r.ShellRunner = &fakeShellRunner{runFunc: func(cmd ShellCommand) error {
			tasks = append(tasks, cmd.TaskName)
			if len(tasks) == 1 {
				return os.WriteFile(source, []byte("edited during build"), 0o644)
			}
			cancel()
			return nil
		}}

		require.ErrorIs(t, r.Watch(ctx, name, "", minWatchInterval), context.Canceled)
	})
	return tasks
}
