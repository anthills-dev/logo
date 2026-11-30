package cache

import (
	"container/list"
	"sync"
	"time"
)

type entry[V any] struct {
	key     string
	val     V
	size    int64
	expires time.Time
}

type LRU[V any] struct {
	mu    sync.Mutex
	max   int64
	used  int64
	order *list.List
	items map[string]*list.Element
}

func New[V any](maxBytes int64) *LRU[V] {
	return &LRU[V]{
		max:   maxBytes,
		order: list.New(),
		items: make(map[string]*list.Element),
	}
}

func (c *LRU[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var zero V
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	e := el.Value.(*entry[V])
	if time.Now().After(e.expires) {
		c.remove(el)
		return zero, false
	}
	c.order.MoveToFront(el)
	return e.val, true
}

func (c *LRU[V]) Set(key string, val V, size int64, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if el, ok := c.items[key]; ok {
		c.remove(el)
	}
	if size > c.max {
		return
	}
	c.items[key] = c.order.PushFront(&entry[V]{key: key, val: val, size: size, expires: time.Now().Add(ttl)})
	c.used += size
	for c.used > c.max {
		c.remove(c.order.Back())
	}
}

func (c *LRU[V]) Stats() (items int, used, max int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items), c.used, c.max
}

func (c *LRU[V]) remove(el *list.Element) {
	e := c.order.Remove(el).(*entry[V])
	delete(c.items, e.key)
	c.used -= e.size
}
