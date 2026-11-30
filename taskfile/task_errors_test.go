package taskfile

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJoinTaskErrorsWithoutFailureIsNil(t *testing.T) {
	assert.NoError(t, joinTaskErrors(nil))
	assert.NoError(t, joinTaskErrors([]error{nil, nil}))
}

func TestJoinTaskErrorsReturnsLoneFailureAsIs(t *testing.T) {
	failure := errors.New("boom")

	got := joinTaskErrors([]error{nil, failure, nil})

	assert.Same(t, failure, got)
}

func TestJoinTaskErrorsReturnsLoneValueFailureAsIs(t *testing.T) {
	// context.DeadlineExceeded is a value, not a pointer.
	got := joinTaskErrors([]error{nil, context.DeadlineExceeded})

	assert.Equal(t, context.DeadlineExceeded, got)
}

func TestJoinTaskErrorsReturnsFailureReportedByEveryTaskAsIs(t *testing.T) {
	failure := errors.New("boom")

	got := joinTaskErrors([]error{failure, nil, failure})

	assert.Same(t, failure, got)
}

func TestJoinTaskErrorsKeepsDistinctFailuresInOrder(t *testing.T) {
	first, second := errors.New("first"), errors.New("second")

	got := joinTaskErrors([]error{first, nil, second, first})

	require.EqualError(t, got, "first\nsecond")
	require.ErrorIs(t, got, first)
	require.ErrorIs(t, got, second)
}

func TestJoinTaskErrorsPrintsDistinctFailuresLikeErrorsJoin(t *testing.T) {
	// Empty messages still get their own line.
	failures := []error{errors.New(""), errors.New("second"), errors.New("")}

	got := joinTaskErrors(failures)

	require.EqualError(t, got, errors.Join(failures...).Error())
}

func TestJoinTaskErrorsKeepsLookalikeFailuresApart(t *testing.T) {
	// Two tasks failing the same way are two failures.
	got := joinTaskErrors([]error{errors.New("exit status 1"), errors.New("exit status 1")})

	require.EqualError(t, got, "exit status 1\nexit status 1")
}

func TestJoinTaskErrorsKeepsEqualValueFailuresApart(t *testing.T) {
	// Equal values can't be told from two failures that happen to be equal.
	got := joinTaskErrors([]error{context.DeadlineExceeded, context.DeadlineExceeded})

	require.EqualError(t, got, "context deadline exceeded\ncontext deadline exceeded")
}

func TestJoinTaskErrorsPrintsFailuresSharedByDeeperLevelsOnce(t *testing.T) {
	a, b, c := errors.New("a"), errors.New("b"), errors.New("c")
	left := joinTaskErrors([]error{a, b})
	right := joinTaskErrors([]error{a, c})

	got := joinTaskErrors([]error{left, right})

	require.EqualError(t, got, "a\nb\nc")
}

func TestJoinTaskErrorsPrintsAggregateReachedAlongTwoPathsOnce(t *testing.T) {
	// A task shared by two others hands both the same result.
	a, b, c := errors.New("a"), errors.New("b"), errors.New("c")
	shared := joinTaskErrors([]error{a, b})

	got := joinTaskErrors([]error{joinTaskErrors([]error{shared, c}), shared})

	require.EqualError(t, got, "a\nb\nc")
}

func TestJoinTaskErrorsKeepsDeeperAggregatesInTheTree(t *testing.T) {
	// The error a dependency returned is still found in its dependents'
	// errors, and each level holds its direct failures only: copying every
	// failure below would grow with the square of the depth.
	deeper := joinTaskErrors([]error{errors.New("a"), errors.New("b")})
	own := errors.New("c")

	got := joinTaskErrors([]error{deeper, own})

	require.ErrorIs(t, got, deeper)
	group, ok := errors.AsType[*tasksError](got)
	require.True(t, ok)
	assert.Equal(t, []error{deeper, own}, group.Unwrap())
}

func TestJoinTaskErrorsFailuresCanBeAppendedToIndependently(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	group, ok := errors.AsType[*tasksError](joinTaskErrors([]error{a, nil, b, a}))
	require.True(t, ok)

	first := append(group.Unwrap(), errors.New("first"))
	second := append(group.Unwrap(), errors.New("second"))

	require.EqualError(t, first[len(first)-1], "first")
	require.EqualError(t, second[len(second)-1], "second")
}

func TestJoinTaskErrorsPassesLoneAggregateThrough(t *testing.T) {
	aggregate := joinTaskErrors([]error{errors.New("a"), errors.New("b")})

	got := joinTaskErrors([]error{nil, aggregate})

	assert.Same(t, aggregate, got)
}

func TestJoinTaskErrorsKeepsWrappedAggregateWhole(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	wrapped := fmt.Errorf("stage: %w", joinTaskErrors([]error{a, b}))

	got := joinTaskErrors([]error{wrapped, b})

	require.EqualError(t, got, "stage: a\nb\nb")
}

func TestJoinTaskErrorsPrintsManyFailuresOnce(t *testing.T) {
	var failures []error
	var messages []string
	for i := range 100 {
		message := fmt.Sprintf("failure %d", i)
		messages = append(messages, message)
		failures = append(failures, errors.New(message))
	}
	left := joinTaskErrors(failures[:70])
	right := joinTaskErrors(failures[30:])

	got := joinTaskErrors([]error{left, right, left})

	require.EqualError(t, got, strings.Join(messages, "\n"))
}

// listError can't be compared: == on two of them panics.
type listError []string

func (e listError) Error() string { return strings.Join(e, ", ") }

func TestJoinTaskErrorsToleratesUncomparableFailures(t *testing.T) {
	got := joinTaskErrors([]error{listError{"a", "b"}, listError{"a", "b"}})

	require.EqualError(t, got, "a, b\na, b")
}

func TestJoinTaskErrorsKeepsEveryFailureReachable(t *testing.T) {
	notFound := &TaskNotFoundError{Name: "missing"}

	got := joinTaskErrors([]error{joinTaskErrors([]error{errors.New("a"), errors.New("b")}), notFound})

	found, ok := errors.AsType[*TaskNotFoundError](got)
	require.True(t, ok)
	assert.Same(t, notFound, found)
}

func TestFailingDepSharedByTwoTasksIsReportedOnce(t *testing.T) {
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"all":   {Deps: []Dep{{Task: "build"}, {Task: "test"}}},
		"build": {Deps: []Dep{{Task: "gen"}}},
		"test":  {Deps: []Dep{{Task: "gen"}}},
		"gen":   {Cmds: []Cmd{{Cmd: "false"}}},
	}}, dir)
	execs := captureExecs(r)

	err := r.Run("all", "")

	require.EqualError(t, err, `task "gen": exit status 1`)
	assert.Len(t, *execs, 1)
}

func TestFailingDepsSharedAcrossLevelsAreEachReportedOnce(t *testing.T) {
	// Two failures, each reachable through four paths.
	dir := t.TempDir()
	shared := []Dep{{Task: "gen"}, {Task: "lint"}}
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"all":  {Deps: []Dep{{Task: "api"}, {Task: "web"}}},
		"api":  {Deps: []Dep{{Task: "lib"}, {Task: "cli"}}},
		"web":  {Deps: []Dep{{Task: "lib"}, {Task: "cli"}}},
		"lib":  {Deps: shared},
		"cli":  {Deps: shared},
		"gen":  {Cmds: []Cmd{{Cmd: "false"}}},
		"lint": {Cmds: []Cmd{{Cmd: "false"}}},
	}}, dir)

	err := r.Run("all", "")

	require.EqualError(t, err, "task \"gen\": exit status 1\ntask \"lint\": exit status 1")
}

func TestFailingDepsAreListedOnePerLineInDepOrder(t *testing.T) {
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"all":   {Deps: []Dep{{Task: "build"}, {Task: "test"}}},
		"build": {Cmds: []Cmd{{Cmd: "false"}}},
		"test":  {Cmds: []Cmd{{Cmd: "false"}}},
	}}, dir)

	err := r.Run("all", "")

	require.EqualError(t, err, "task \"build\": exit status 1\ntask \"test\": exit status 1")
}

func TestFailureDeepInDepChainSurfacesUnchanged(t *testing.T) {
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"a": {Deps: []Dep{{Task: "b"}}},
		"b": {Deps: []Dep{{Task: "c"}}},
		"c": {Deps: []Dep{{Task: "missing"}}},
	}}, dir)

	err := r.Run("a", "")

	require.EqualError(t, err, `task "missing" not found`)
	_, isNotFound := errors.AsType[*TaskNotFoundError](err)
	assert.True(t, isNotFound)
}

func TestErrorOfDepIsFoundInErrorOfItsDependents(t *testing.T) {
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"all":   {Deps: []Dep{{Task: "pack"}, {Task: "lint"}}},
		"pack":  {Deps: []Dep{{Task: "build"}, {Task: "test"}}},
		"build": {Cmds: []Cmd{{Cmd: "false"}}},
		"test":  {Cmds: []Cmd{{Cmd: "false"}}},
		"lint":  {Cmds: []Cmd{{Cmd: "false"}}},
	}}, dir)

	pack := r.Run("pack", "")
	all := r.Run("all", "")

	require.Error(t, pack)
	require.ErrorIs(t, all, pack)
}

func TestCancellationAmongDepFailuresDoesNotPoisonRetry(t *testing.T) {
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"all":   {Deps: []Dep{{Task: "build"}, {Task: "test"}}},
		"build": {Cmds: []Cmd{{Cmd: "build"}}},
		"test":  {Cmds: []Cmd{{Cmd: "test"}}},
	}}, dir)
	r.ShellRunner = &fakeShellRunner{runFunc: func(req ShellCommand) error {
		if req.TaskName == "build" {
			return context.Canceled
		}
		return errors.New("exit status 1")
	}}
	require.ErrorIs(t, r.Run("all", ""), context.Canceled)

	r.ShellRunner = &fakeShellRunner{}
	execs := captureExecs(r)

	// `all` was cancelled, so it runs again. `test` failed for good, and
	// that result is still the memoized one.
	require.EqualError(t, r.Run("all", ""), `task "test": exit status 1`)
	require.Len(t, *execs, 1)
	assert.Equal(t, "build", (*execs)[0].Command)
}

// lateCancellationError only turns out to be a cancellation once cancelled is
// set, like an error whose cause is filled in after the fact.
type lateCancellationError struct{ cancelled *atomic.Bool }

func (e lateCancellationError) Error() string { return "interrupted" }

func (e lateCancellationError) Is(target error) bool {
	return target == context.Canceled && e.cancelled.Load()
}

func TestFailedDepsRunAgainOnceTheirErrorsTurnOutToBeCancellations(t *testing.T) {
	// Whether a failed task may run again is asked of its error as it is
	// now, not as it was when the failures were put together.
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"all":   {Deps: []Dep{{Task: "build"}, {Task: "test"}}},
		"build": {Cmds: []Cmd{{Cmd: "build"}}},
		"test":  {Cmds: []Cmd{{Cmd: "test"}}},
	}}, dir)
	var cancelled atomic.Bool
	r.ShellRunner = &fakeShellRunner{runFunc: func(ShellCommand) error { return lateCancellationError{&cancelled} }}
	require.Error(t, r.Run("all", ""))

	cancelled.Store(true)
	r.ShellRunner = &fakeShellRunner{}

	// Each call drops one level of remembered results: `all`, then its deps.
	require.Error(t, r.Run("all", ""))
	require.Error(t, r.Run("all", ""))
	require.NoError(t, r.Run("all", ""))
}

func TestPatternReportsSharedFailingDepOnce(t *testing.T) {
	dir := t.TempDir()
	r := newTestRunner(t, &Config{Dir: dir, Tasks: map[string]Task{
		"api:test": {Deps: []Dep{{Task: "gen"}}},
		"web:test": {Deps: []Dep{{Task: "gen"}}},
		"gen":      {Cmds: []Cmd{{Cmd: "false"}}},
	}}, dir)

	err := r.Run("...:test", "")

	require.EqualError(t, err, `task "gen": exit status 1`)
}
