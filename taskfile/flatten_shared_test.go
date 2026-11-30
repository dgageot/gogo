package taskfile

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlattenFileSharedBySeveralFilesKeepsFirstWinsPrecedence(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"gogo.yaml": `flatten: [a.yml, b.yml]
`,
		"a.yml": `flatten: [shared.yml]
vars:
  WHO: a
tasks:
  build:
    cmd: from-a
`,
		"b.yml": `flatten: [shared.yml]
vars:
  WHO: b
  SHARED: b
  ONLY_B: b
tasks:
  lint:
    cmd: from-b
  test:
    cmd: from-b
`,
		"shared.yml": `vars:
  WHO: shared
  SHARED: shared
tasks:
  build:
    cmd: from-shared
  lint:
    cmd: from-shared
`,
	})

	tf, err := LoadWithIncludes(dir)
	require.NoError(t, err)

	// a.yml beats the file it flattens; shared.yml, merged below a.yml, beats b.yml.
	assert.Equal(t, "from-a", tf.Tasks["build"].Cmds[0].Cmd)
	assert.Equal(t, "from-shared", tf.Tasks["lint"].Cmds[0].Cmd)
	assert.Equal(t, "from-b", tf.Tasks["test"].Cmds[0].Cmd)
	assert.Len(t, tf.Tasks, 3)
	assert.Equal(t, map[string]Var{
		"WHO":    {Value: "a"},
		"SHARED": {Value: "shared"},
		"ONLY_B": {Value: "b"},
	}, tf.Vars)
}

func TestFlattenFileSharedByTwoNamespacesMergesIntoBoth(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"gogo.yaml": `includes: [api, web]
`,
		"api/gogo.yaml": `flatten: [../shared.yml]
`,
		"web/gogo.yaml": `flatten: [../shared.yml]
`,
		"shared.yml": `vars:
  TOOL: linter
tasks:
  lint:
    dir: src
    cmd: lint
`,
	})

	tf, err := LoadWithIncludes(dir)
	require.NoError(t, err)

	require.Contains(t, tf.Tasks, "api:lint")
	require.Contains(t, tf.Tasks, "web:lint")
	assert.Equal(t, filepath.Join(dir, "api", "src"), tf.Tasks["api:lint"].Dir)
	assert.Equal(t, filepath.Join(dir, "web", "src"), tf.Tasks["web:lint"].Dir)
	assert.Equal(t, Var{Value: "linter"}, tf.NamespaceVars["api"]["TOOL"])
	assert.Equal(t, Var{Value: "linter"}, tf.NamespaceVars["web"]["TOOL"])
}

func TestRepeatedFlattenStillReloadsIncludesBelowIt(t *testing.T) {
	// shared.yml includes x and is flattened three times: into `a`, into
	// `a:sub`, then into `a` again. Each time x is loaded, its dir is pointed
	// at that namespace, so the last one wins. Skipping the third merge
	// because shared.yml is already in `a` would leave x in `a:sub`.
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"gogo.yaml": `includes: [a]
`,
		"shared.yml": `includes: [x]
`,
		"x/gogo.yaml": `tasks:
  build:
    cmd: build-x
`,
		"a/gogo.yaml": `flatten: [first.yml, last.yml]
`,
		"a/first.yml": `flatten: [../shared.yml]
includes: [sub]
`,
		"a/sub/gogo.yaml": `flatten: [../../shared.yml]
`,
		"a/last.yml": `flatten: [../shared.yml]
`,
	})

	tf, err := LoadWithIncludes(dir)
	require.NoError(t, err)

	assert.Equal(t, "a:x", tf.Namespaces[filepath.Join(dir, "x")])
	assert.Contains(t, tf.Tasks, "a:x:build")
	assert.Contains(t, tf.Tasks, "a:sub:x:build")
}

func TestFlattenCycleIsRejectedAfterSharedFileWasMerged(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"gogo.yaml": `flatten: [a.yml, b.yml]
`,
		"a.yml": `flatten: [shared.yml]
`,
		"b.yml": `flatten: [shared.yml, c.yml]
`,
		"c.yml": `flatten: [b.yml]
`,
		"shared.yml": `tasks:
  lint:
    cmd: lint
`,
	})

	_, err := LoadWithIncludes(dir)

	require.ErrorContains(t, err, `cyclic flatten "b.yml" detected in `+filepath.Join(dir, "c.yml"))
}

func TestDeeplySharedFlattenFilesAreMergedOnce(t *testing.T) {
	// Each file flattens the next one twice. Merging a file once per path
	// leading to it would parse the last one a million times.
	const depth = 20
	dir := t.TempDir()
	files := map[string]string{
		"gogo.yaml":                   "flatten: [f0.yml]\n",
		fmt.Sprintf("f%d.yml", depth): "tasks:\n  leaf:\n    cmd: leaf\n",
	}
	for i := range depth {
		files[fmt.Sprintf("f%d.yml", i)] = fmt.Sprintf("flatten: [f%d.yml, f%d.yml]\n", i+1, i+1)
	}
	writeFiles(t, dir, files)

	var tf *Config
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		tf, err = LoadWithIncludes(dir)
	}()

	select {
	case <-done:
		require.NoError(t, err)
		assert.Contains(t, tf.Tasks, "leaf")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "shared flatten files are merged once per path")
	}
}
