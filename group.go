package ratelimit

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/yylego/heapx"
)

// expireItem tracks each request name and its access time in the heap
type expireItem struct {
	key        string
	accessNano int64
	lm         *Limiter
}

// Group tracks independent rate limits with heap-based eviction and mutex protection
// Each map element corresponds to one heap node, without duplicates
type Group struct {
	dataItems         map[string]*heapx.Node[expireItem]
	threshold         int
	windowNano        int64
	mu                *sync.Mutex
	expireHeap        *heapx.Heap[expireItem]
	sweepBatch        int           // max evictions in one sweep
	maxKeys           int           // cap on tracked keys, zero means no cap
	sweepInBackground bool          // when true, Allow() skips sweep
	sweepDone         chan struct{} // close to stop background goroutine
}

// NewGroup creates independent rate limits with the given threshold and window
// Without a background goroutine, Allow() sweeps expired nodes via the min-heap
func NewGroup(threshold int, window time.Duration) *Group {
	return &Group{
		dataItems:  make(map[string]*heapx.Node[expireItem]),
		threshold:  threshold,
		windowNano: window.Nanoseconds(),
		mu:         &sync.Mutex{},
		expireHeap: heapx.New[expireItem](func(a, b expireItem) bool {
			return a.accessNano < b.accessNano
		}),
		sweepBatch: math.MaxInt, // default: one sweep can remove each expired node
	}
}

// SetSweepBatch caps the nodes removed in one sweep
func (G *Group) SetSweepBatch(n int) {
	G.mu.Lock()
	G.sweepBatch = n
	G.mu.Unlock()
}

// SetMaxKeys caps the tracked keys; once the cap is reached, Allow rejects new keys and keeps counting existing ones
// Evicting old keys would let a flood of new names push out a key that is being limited, so the cap keeps old keys
// Zero / negative means no cap, the default
//
// SetMaxKeys 限制同时跟踪的键数；满了以后 Allow 对新键一律拒绝，旧键照常计数
// 不挤掉旧键：挤掉的话，攻击者换一批新名字就能把正在受限的键冲掉，让限流失效
// 零或负数表示不设上限，这也是默认值
func (G *Group) SetMaxKeys(n int) {
	G.mu.Lock()
	G.maxKeys = n
	G.mu.Unlock()
}

// Delete drops the key's count, so its next request gets a fresh limit
// Delete 清掉这个键的计数，下一次请求重新开始计数；键不存在时什么也不做
func (G *Group) Delete(key string) {
	G.mu.Lock()
	if node, ok := G.dataItems[key]; ok {
		G.expireHeap.Remove(node)
		delete(G.dataItems, key)
	}
	G.mu.Unlock()
}

// Allow checks if the named request is within its limit
func (G *Group) Allow(key string) bool {
	G.mu.Lock()
	now := time.Now().UnixNano()

	if !G.sweepInBackground {
		G.sweep(now)
	}

	node, ok := G.dataItems[key]
	if !ok {
		if G.maxKeys > 0 && len(G.dataItems) >= G.maxKeys {
			G.mu.Unlock()
			return false
		}
		node = G.expireHeap.Push(expireItem{
			key:        key,
			accessNano: now,
			lm:         NewLimiterWithWindow(G.threshold, time.Duration(G.windowNano)),
		})
		G.dataItems[key] = node
	} else {
		node.Value.accessNano = now
		G.expireHeap.Fix(node)
	}
	lm := node.Value.lm
	G.mu.Unlock()

	// lm has its own mutex, no need to hold group lock
	return lm.Allow()
}

// StartSweepGoroutine starts a background goroutine that sweeps expired keys on a fixed tick
// Once started, Allow() stops inline sweep — the background goroutine handles it
// Use CloseSweepGoroutine() to close and switch back to inline sweep
// A non-positive tick returns an error without changing the sweep state.
// 间隔不大于零时返回错误，清理状态保持原状。
func (G *Group) StartSweepGoroutine(tick time.Duration) error {
	if tick <= 0 {
		return errors.New("sweep tick must be positive")
	}
	G.mu.Lock()
	if G.sweepInBackground {
		G.mu.Unlock()
		return nil
	}
	G.sweepInBackground = true
	G.sweepDone = make(chan struct{})
	done := G.sweepDone
	G.mu.Unlock()

	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				G.mu.Lock()
				G.sweep(time.Now().UnixNano())
				G.mu.Unlock()
			}
		}
	}()
	return nil
}

// CloseSweepGoroutine closes the background sweep goroutine and switches back to inline sweep
func (G *Group) CloseSweepGoroutine() {
	G.mu.Lock()
	if G.sweepInBackground {
		close(G.sweepDone)
		G.sweepInBackground = false
	}
	G.mu.Unlock()
}

// KeysCount returns the count of active keys in the group
func (G *Group) KeysCount() int {
	G.mu.Lock()
	n := len(G.dataItems)
	G.mu.Unlock()
	return n
}

// sweep removes idle keys from the heap top, up to sweepBatch
func (G *Group) sweep(now int64) {
	cutoff := now - G.windowNano
	count := 0
	for G.expireHeap.Len() > 0 {
		if count >= G.sweepBatch {
			break
		}
		top := G.expireHeap.Peek()
		if top == nil || top.Value.accessNano > cutoff {
			break
		}
		G.expireHeap.Pop()
		delete(G.dataItems, top.Value.key)
		count++
	}
}
