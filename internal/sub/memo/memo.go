// Package memo keeps what the subscriptions work out again and again from the same settings
// (the rules of a text, a compiled pattern, a downloaded list, a routing profile) in a cache of
// a bounded size: past it, the entry used longest ago goes. The caches are safe for concurrent
// use.
package memo

import lru "github.com/hashicorp/golang-lru/v2"

// New is a cache of size entries at most.
func New[K comparable, V any](size int) *lru.Cache[K, V] {
	c, err := lru.New[K, V](size)
	if err != nil {
		panic(err) // a size below 1, a mistake of the caller's
	}
	return c
}
