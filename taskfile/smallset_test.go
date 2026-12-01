package taskfile

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSmallSetRemembersMoreMembersThanItsFixedArrayHolds(t *testing.T) {
	var set smallSet[string]
	assert.False(t, set.has("m0"))

	count := len(set.first) * 3
	for i := range count {
		set.add(fmt.Sprintf("m%d", i))
	}

	for i := range count {
		assert.True(t, set.has(fmt.Sprintf("m%d", i)), "m%d", i)
	}
	assert.False(t, set.has(fmt.Sprintf("m%d", count)))
}

func TestSmallSetHoldsAHandfulOfMembersWithoutAllocating(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		var set smallSet[string]
		for _, member := range []string{"go", "go-lint", "go-vendored"} {
			set.add(member)
		}
		if !set.has("go-lint") || set.has("proto") {
			t.Fail()
		}
	})

	assert.Zero(t, allocs)
}
