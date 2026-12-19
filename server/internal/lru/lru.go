// Package lru is a byte-budgeted least-recently-used cache. Callers state the cost of every
// entry, so the budget maps to a memory limit instead of an entry count.
package lru

import (
	"container/list"
	"sync"
)

// Observer receives cache events for metrics. All methods must be safe for concurrent use.
type Observer interface {
	Hit(cache string)
	Miss(cache string)
	Evict(cache string, entries int)
	// Bytes reports the cost currently held after every change.
	Bytes(cache string, bytes int64)
}

// NopObserver ignores every event.
type NopObserver struct{}

// Hit implements Observer.
func (NopObserver) Hit(string) {}

// Miss implements Observer.
func (NopObserver) Miss(string) {}

// Evict implements Observer.
func (NopObserver) Evict(string, int) {}

// Bytes implements Observer.
func (NopObserver) Bytes(string, int64) {}

type entry[K comparable, V any] struct {
	key   K
	value V
	cost  int64
}

// Cache evicts the least recently used entries once the summed cost exceeds the budget.
type Cache[K comparable, V any] struct {
	name   string
	budget int64
	obs    Observer

	mu    sync.Mutex
	used  int64
	order *list.List // front = most recently used
	items map[K]*list.Element
}

// New returns an empty cache. A nil observer is allowed.
func New[K comparable, V any](name string, budget int64, obs Observer) *Cache[K, V] {
	if obs == nil {
		obs = NopObserver{}
	}
	return &Cache[K, V]{name: name, budget: budget, obs: obs, order: list.New(), items: map[K]*list.Element{}}
}

// Get returns the value for key and marks it most recently used.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	el, ok := c.items[key]
	if !ok {
		c.mu.Unlock()
		c.obs.Miss(c.name)
		var zero V
		return zero, false
	}
	c.order.MoveToFront(el)
	value := el.Value.(*entry[K, V]).value
	c.mu.Unlock()
	c.obs.Hit(c.name)
	return value, true
}

// Add stores value with its cost, replacing any previous value for key. An entry costing more
// than the whole budget is not stored: it would evict everything and still not fit.
func (c *Cache[K, V]) Add(key K, value V, cost int64) {
	c.mu.Lock()
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
	if cost > c.budget {
		used := c.used
		c.mu.Unlock()
		c.obs.Bytes(c.name, used)
		return
	}
	c.items[key] = c.order.PushFront(&entry[K, V]{key: key, value: value, cost: cost})
	c.used += cost
	evicted := 0
	for c.used > c.budget {
		c.removeElement(c.order.Back())
		evicted++
	}
	used := c.used
	c.mu.Unlock()
	if evicted > 0 {
		c.obs.Evict(c.name, evicted)
	}
	c.obs.Bytes(c.name, used)
}

// Clear drops every entry.
func (c *Cache[K, V]) Clear() {
	c.mu.Lock()
	c.order.Init()
	c.items = map[K]*list.Element{}
	c.used = 0
	c.mu.Unlock()
	c.obs.Bytes(c.name, 0)
}

// Bytes returns the summed cost of the held entries.
func (c *Cache[K, V]) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}

// Len returns the number of held entries.
func (c *Cache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// removeElement drops el; the caller holds c.mu.
func (c *Cache[K, V]) removeElement(el *list.Element) {
	e := c.order.Remove(el).(*entry[K, V])
	delete(c.items, e.key)
	c.used -= e.cost
}
