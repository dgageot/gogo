package taskfile

import "slices"

// smallSet is a set that usually holds a handful of members. The first ones
// sit in a fixed array, so the usual case allocates nothing; a map takes over
// past that, so a lookup stays cheap however many members there are.
type smallSet[T comparable] struct {
	first [8]T
	n     int
	rest  map[T]struct{}
}

func (s *smallSet[T]) has(v T) bool {
	if slices.Contains(s.first[:s.n], v) {
		return true
	}
	_, ok := s.rest[v]
	return ok
}

func (s *smallSet[T]) add(v T) {
	if s.n < len(s.first) {
		s.first[s.n] = v
		s.n++
		return
	}
	if s.rest == nil {
		s.rest = make(map[T]struct{})
	}
	s.rest[v] = struct{}{}
}
