package lru

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

type counts struct {
	mu                    sync.Mutex
	hits, misses, evicted int
	bytes                 int64
}

func (c *counts) Hit(string)  { c.mu.Lock(); c.hits++; c.mu.Unlock() }
func (c *counts) Miss(string) { c.mu.Lock(); c.misses++; c.mu.Unlock() }
func (c *counts) Evict(_ string, n int) {
	c.mu.Lock()
	c.evicted += n
	c.mu.Unlock()
}
func (c *counts) Bytes(_ string, b int64) { c.mu.Lock(); c.bytes = b; c.mu.Unlock() }

func TestEvictsLeastRecentlyUsedUnderBudget(t *testing.T) {
	obs := &counts{}
	c := New[string, int]("test", 100, obs)
	c.Add("a", 1, 40)
	c.Add("b", 2, 40)
	_, ok := c.Get("a") // a becomes most recent, b is the eviction candidate
	require.True(t, ok)
	c.Add("c", 3, 40) // 120 > 100: evict b

	_, ok = c.Get("b")
	require.False(t, ok, "b was least recently used")
	_, ok = c.Get("a")
	require.True(t, ok)
	_, ok = c.Get("c")
	require.True(t, ok)
	require.LessOrEqual(t, c.Bytes(), int64(100))
	require.Equal(t, 1, obs.evicted)
	require.Equal(t, int64(80), obs.bytes)
	require.Equal(t, 3, obs.hits)
	require.Equal(t, 1, obs.misses)
}

func TestBudgetHoldsUnderManyInserts(t *testing.T) {
	const budget = 1000
	c := New[string, int]("test", budget, nil)
	for i := range 500 {
		c.Add(fmt.Sprint(i), i, 37)
		require.LessOrEqual(t, c.Bytes(), int64(budget))
	}
	require.Equal(t, budget/37, c.Len())
}

func TestEntryLargerThanBudgetIsNotStored(t *testing.T) {
	c := New[string, int]("test", 10, nil)
	c.Add("small", 1, 5)
	c.Add("huge", 2, 11)
	_, ok := c.Get("huge")
	require.False(t, ok)
	_, ok = c.Get("small")
	require.True(t, ok, "an oversized entry must not flush the cache")
}

func TestAddReplacesAndAccountsCost(t *testing.T) {
	c := New[string, string]("test", 100, nil)
	c.Add("k", "v1", 60)
	c.Add("k", "v2", 30)
	v, _ := c.Get("k")
	require.Equal(t, "v2", v)
	require.Equal(t, int64(30), c.Bytes())
	require.Equal(t, 1, c.Len())
}

func TestClear(t *testing.T) {
	c := New[string, int]("test", 100, nil)
	c.Add("a", 1, 10)
	c.Clear()
	_, ok := c.Get("a")
	require.False(t, ok)
	require.Zero(t, c.Bytes())
}
