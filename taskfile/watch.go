package taskfile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"
)

const minWatchInterval = 10 * time.Millisecond

// dirPatterns pairs a directory with its source glob patterns.
type dirPatterns struct {
	Dir      string
	Patterns []string
}

// collectSources gathers all source patterns from the task and its dependencies (recursively),
// preserving each task's working directory. Preset references in task.Sources
// are expanded against the config's preset map (with built-ins applied).
// Tasks whose sources fail to resolve are silently skipped — the actual
// run-time error is surfaced by isUpToDate.
func (r *Runner) collectSources(taskName string, visited map[string]struct{}) []dirPatterns {
	if _, ok := visited[taskName]; ok {
		return nil
	}
	visited[taskName] = struct{}{}

	task, ok := r.tf.Tasks[taskName]
	if !ok {
		return nil
	}

	var result []dirPatterns
	if len(task.Sources) > 0 {
		if resolved, err := r.tf.taskSources([]string(task.Sources)); err == nil && len(resolved) > 0 {
			result = append(result, dirPatterns{
				Dir:      r.taskDir(&task),
				Patterns: resolved,
			})
		}
	}
	for _, dep := range task.Deps {
		// A `...:` pattern dep contributes the sources of every match —
		// otherwise watch would run those tasks but never see their edits.
		if isTaskPattern(dep.Task) {
			if names, err := r.expandPattern(dep.Task); err == nil {
				for _, name := range names {
					result = append(result, r.collectSources(name, visited)...)
				}
			}
			continue
		}
		resolved, err := r.resolveTask(dep.Task)
		if err != nil {
			continue
		}
		result = append(result, r.collectSources(resolved, visited)...)
	}

	return result
}

// watchedGroups returns the source groups to poll for a task: its own and
// its dependencies', each distinct group once.
func (r *Runner) watchedGroups(taskName string) []dirPatterns {
	return distinctGroups(r.collectSources(taskName, make(map[string]struct{})))
}

// distinctGroups drops repeated groups, keeping each first occurrence in
// order. Tasks commonly share one source set (several tasks using the `go`
// preset from the same dir), and polling a repeat re-reads the same files
// only to reach the same answer.
func distinctGroups(groups []dirPatterns) []dirPatterns {
	if len(groups) < 2 {
		return groups
	}
	seen := make(map[string]struct{}, len(groups))
	distinct := make([]dirPatterns, 0, len(groups))
	var key []byte
	for _, g := range groups {
		// Quoting keeps the key unambiguous whatever the patterns contain.
		key = strconv.AppendQuote(key[:0], g.Dir)
		for _, pattern := range g.Patterns {
			key = strconv.AppendQuote(append(key, ' '), pattern)
		}
		if _, dup := seen[string(key)]; dup {
			continue
		}
		seen[string(key)] = struct{}{}
		distinct = append(distinct, g)
	}
	return distinct
}

// multiSourcesChecksum computes a combined checksum across multiple dir/pattern groups.
func multiSourcesChecksum(groups []dirPatterns) (string, error) {
	h := sha256.New()
	for _, g := range groups {
		checksum, err := sourcesChecksum(g.Dir, g.Patterns)
		if err != nil {
			return "", err
		}
		h.Write([]byte(checksum))
		h.Write([]byte{0}) // empty groups must still occupy a position
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Watch runs the named task, then polls its sources and re-runs when they change.
// It stops gracefully when the context is cancelled.
func (r *Runner) Watch(ctx context.Context, name, cliArgs string, interval time.Duration) error {
	if interval < minWatchInterval {
		return fmt.Errorf("watch interval must be at least %s", minWatchInterval)
	}

	// A pattern has no single source set or task identity to poll; watching
	// one match set is ambiguous, so reject it with a targeted message
	// rather than the generic not-found error resolveTask would produce.
	if isTaskPattern(name) {
		return fmt.Errorf("patterns like %q are not supported with --watch", name)
	}

	resolved, err := r.resolveInvocation(name)
	if err != nil {
		return err
	}

	sources := r.watchedGroups(resolved)
	if len(sources) == 0 {
		return fmt.Errorf("task %q has no sources, cannot watch", name)
	}

	// Snapshot before execution so edits made during the first build are
	// detected by the next poll rather than absorbed into the baseline.
	lastChecksum, err := multiSourcesChecksum(sources)
	if err != nil {
		return fmt.Errorf("computing sources checksum: %w", err)
	}

	if err := r.runNamed(ctx, resolved, cliArgs, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fmt.Fprintln(r.outputWriter(r.IO.Stderr), err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		newChecksum, err := multiSourcesChecksum(sources)
		if err != nil {
			return fmt.Errorf("computing sources checksum: %w", err)
		}
		if newChecksum == lastChecksum {
			continue
		}
		lastChecksum = newChecksum

		r.logTask(colorYellow, resolved, "sources changed, re-running...")

		// Reset dedup state so tasks can re-run
		r.ResetRan()

		if err := r.runNamed(ctx, resolved, cliArgs, nil); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintln(r.outputWriter(r.IO.Stderr), err)
		}
	}
}
