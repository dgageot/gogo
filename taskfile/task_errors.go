package taskfile

import (
	"reflect"
	"strings"
)

// tasksError holds the failures of tasks that ran side by side, the way
// errors.Join does, so errors.Is and errors.As see the same tree.
type tasksError struct {
	errs []error
}

// Error prints the failures one per line, as errors.Join does, but each one
// once. A task shared by several others fails once and is reported by each:
// its failure, and any aggregate holding it, is reachable along every path
// leading to that task.
func (e *tasksError) Error() string {
	p := failurePrinter{lines: make([]string, 0, len(e.errs))}
	p.print(e)
	return strings.Join(p.lines, "\n")
}

// failurePrinter collects the messages of the failures below an aggregate.
type failurePrinter struct {
	lines []string
	seen  smallSet[error]
}

func (p *failurePrinter) print(group *tasksError) {
	for _, err := range group.errs {
		if identifiesFailure(err) {
			if p.seen.has(err) {
				continue
			}
			p.seen.add(err)
		}
		if nested, ok := err.(*tasksError); ok { //nolint:errorlint // a wrapped aggregate prints as its wrapper says
			p.print(nested)
			continue
		}
		p.lines = append(p.lines, err.Error())
	}
}

// Unwrap exposes the failures to errors.Is and errors.As.
func (e *tasksError) Unwrap() []error {
	return e.errs
}

// identifiesFailure reports whether err can be recognized when it comes up
// again. Only a pointer can: two equal values may be two failures, and other
// kinds may not even be comparable.
func identifiesFailure(err error) bool {
	return reflect.ValueOf(err).Kind() == reflect.Pointer
}

// joinTaskErrors aggregates the results of tasks that ran side by side.
//
// A failure that is the only one is returned as is, including when several
// tasks report that same failure. Wrapping it at every level of the graph
// would repeat it once per path leading to the task that failed.
func joinTaskErrors(errs []error) error {
	for i, err := range errs {
		if err != nil {
			return joinFailures(errs[i:])
		}
	}
	return nil
}

// joinFailures aggregates errs, whose first entry is a failure.
func joinFailures(errs []error) error {
	first := errs[0]
	failed, same := 0, identifiesFailure(first)
	for _, err := range errs {
		if err == nil {
			continue
		}
		failed++
		same = same && err == first //nolint:errorlint // the very same failure, not an equivalent one
	}
	if failed == 1 || same {
		return first
	}

	failures := make([]error, 0, failed)
	for _, err := range errs {
		if err != nil {
			failures = append(failures, err)
		}
	}
	return &tasksError{errs: failures}
}
