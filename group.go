package ratelimit

import (
	"fmt"
	"sync"
	"time"

	"github.com/yylego/heapx"
)

// expireItem tracks each key and its last access time in the heap
// expireItem 是堆里的一项，记着键和它最近一次被访问的时刻
type expireItem struct {
	key        string
	accessNano int64
	lm         *Limiter
}

// Group gives each key its own rate limit, and removes the keys that went idle
// Each map element corresponds to one heap node, without duplicates
//
// Group 让每个键各自限流，并清掉闲置的键
// 映射表里的每一项对应堆里的一个节点，没有重复
type Group struct {
	dataItems         map[string]*heapx.Node[expireItem]
	threshold         int
	windowNano        int64
	mu                *sync.Mutex
	expireHeap        *heapx.Heap[expireItem]
	sweepBatch        int           // max evictions in one sweep, zero means no cap // 一次最多清掉几个，零表示不设上限
	maxKeys           int           // cap on tracked keys, zero means no cap // 最多跟踪几个键，零表示不设上限
	sweepInBackground bool          // when true, Allow() skips sweep // 为真时 Allow 不再顺手清扫
	sweepDone         chan struct{} // close to stop background goroutine // 关闭它来停掉后台协程
}

// NewGroup creates a group where each key accepts at most threshold requests within the window
// Returns an error when the threshold is not positive, and when the window is below 1ms
// Allow() sweeps expired keys first, so nothing more needs to be started
//
// NewGroup 创建限流组，每个键在窗口内最多放行 threshold 次
// 阈值不是正数、窗口不到 1 毫秒时返回错误
// Allow 会顺手清掉过期的键，不用另外启动清理
func NewGroup(threshold int, window time.Duration) (*Group, error) {
	if err := checkOptions(threshold, window); err != nil {
		return nil, err
	}
	return &Group{
		dataItems:  make(map[string]*heapx.Node[expireItem]),
		threshold:  threshold,
		windowNano: window.Nanoseconds(),
		mu:         &sync.Mutex{},
		expireHeap: heapx.New[expireItem](func(a, b expireItem) bool {
			return a.accessNano < b.accessNano
		}),
	}, nil
}

// SetSweepBatch caps the keys removed in one sweep, so a single Allow does not spend much time on a huge pile of expired keys
// Zero / negative means no cap, the default
//
// SetSweepBatch 限制一次清扫最多清掉几个键，免得过期的键堆得很多时，某一次 Allow 花很久去清
// 零或负数表示不设上限，这也是默认值
func (G *Group) SetSweepBatch(n int) {
	G.mu.Lock()
	G.sweepBatch = n
	G.mu.Unlock()
}

// SetMaxKeys caps the tracked keys; once the cap is reached, Allow rejects new keys and keeps counting existing ones
// Evicting old keys would let a flood of new names push out a key that is being limited, so the cap keeps old keys
// The cost: when outsiders can make up keys, such as account names, a flood of them uses up the cap, and then new keys of honest users are rejected too
// Zero / negative means no cap, the default
//
// SetMaxKeys 限制同时跟踪的键数；满了以后 Allow 对新键一律拒绝，旧键照常计数
// 不挤掉旧键：挤掉的话，攻击者换一批新名字就能把正在受限的键冲掉，让限流失效
// 代价是：键由外人随手能编时（如账号名），有人灌满以后，正常用户的新键也会被拒绝
// 零或负数表示不设上限，这也是默认值
func (G *Group) SetMaxKeys(n int) {
	G.mu.Lock()
	G.maxKeys = n
	G.mu.Unlock()
}

// Delete drops the key's count, so its next request gets a fresh limit
// It drops the attempts of each source: when the key is an account, a Delete on each sign-in also gives a fresh limit to someone guessing its password
//
// Delete 清掉这个键的计数，下一次请求重新开始计数；键不存在时什么也不做
// 清掉的是所有来源的次数：键是账号时，如果每次登录成功都 Delete，正在猜这个账号密码的人也会重新得到全部次数
func (G *Group) Delete(key string) {
	G.mu.Lock()
	if node, ok := G.dataItems[key]; ok {
		G.expireHeap.Remove(node)
		delete(G.dataItems, key)
	}
	G.mu.Unlock()
}

// Allow checks if the key can have one more request, and counts it when it can
// Allow 检查这个键能否再放行一次，放行就计一次数
func (G *Group) Allow(key string) bool {
	_, ok := G.AllowWait(key)
	return ok
}

// AllowWait does the same check as Allow, and a rejected request also gets how much time remains before the key has room again
// It returns at once and does not sleep. Use the wait to show "come back in 3 minutes", and to set `Retry-After` in the response
// The wait is the one at this moment: requests that come in between can take the room first
// A new key rejected because of SetMaxKeys gets the time before the first tracked key expires and gives back its slot
//
// AllowWait 跟 Allow 做同样的检查，被拒绝时还会给出这个键再过多久才有名额
// 调用后马上返回，不会停下来等。时长用来提示"请 3 分钟后再试"，或者填写 Retry-After 响应头
// 时长按此刻计算：这段时间里别的请求可能先占掉名额
// 新键因为 SetMaxKeys 满员而被拒绝时，给出的是最早一个键过期、腾出位置还要多久
func (G *Group) AllowWait(key string) (time.Duration, bool) {
	G.mu.Lock()
	now := sinceStart()

	if !G.sweepInBackground {
		G.sweep(now)
	}

	node, ok := G.dataItems[key]
	if !ok {
		if G.maxKeys > 0 && len(G.dataItems) >= G.maxKeys {
			// In background mode expired keys can be waiting on the next tick, so sweep here to give back the slots
			// 后台清扫时，过期的键可能还在等下一次清扫，所以在这里清一遍，把位置腾出来
			G.sweep(now)
		}
		if G.maxKeys > 0 && len(G.dataItems) >= G.maxKeys {
			// A slot comes back once the key that has been idle the longest expires
			// 闲置最久的那个键过期，就空出一个位置
			wait := time.Duration(G.expireHeap.Peek().Value.accessNano - (now - G.windowNano))
			G.mu.Unlock()
			return wait, false
		}
		node = G.expireHeap.Push(expireItem{
			key:        key,
			accessNano: now,
			lm:         newLimiter(G.threshold, G.windowNano),
		})
		G.dataItems[key] = node
	} else {
		node.Value.accessNano = now
		G.expireHeap.Fix(node)
	}
	lm := node.Value.lm
	G.mu.Unlock()

	// lm has its own mutex, no need to hold group lock
	// lm 有自己的锁，不用占着整个组的锁
	return lm.AllowWait()
}

// StartSweepGoroutine moves the sweep of expired keys to a background goroutine with a fixed tick, and Allow() stops doing it
// Most programs do not need it. Use it when the RAM of expired keys has to be released while no requests come in
// Run CloseSweepGoroutine() once the group is no more in use, otherwise the goroutine keeps running
// Returns an error when the tick is not positive; does nothing when the goroutine is running
//
// StartSweepGoroutine 把清扫过期键的活交给后台协程，按固定间隔执行，Allow 不再顺手清扫
// 一般不用开。只有在没有请求进来的时候，也要把过期键占的内存还回去，才需要它
// 这个组不再使用时要调用 CloseSweepGoroutine，否则协程一直在跑
// 间隔不是正数时返回错误；协程已经在跑时什么也不做
func (G *Group) StartSweepGoroutine(tick time.Duration) error {
	if tick <= 0 {
		return fmt.Errorf("ratelimit: sweep tick %v must be positive", tick)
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
				G.sweep(sinceStart())
				G.mu.Unlock()
			}
		}
	}()
	return nil
}

// CloseSweepGoroutine closes the background sweep goroutine, and Allow() does the sweep again
// CloseSweepGoroutine 关掉后台清扫协程，改回由 Allow 顺手清扫
func (G *Group) CloseSweepGoroutine() {
	G.mu.Lock()
	if G.sweepInBackground {
		close(G.sweepDone)
		G.sweepInBackground = false
	}
	G.mu.Unlock()
}

// KeysCount returns the count of tracked keys, including expired ones that are not swept yet
// KeysCount 返回正在跟踪的键数，过期了还没清掉的也算在里面
func (G *Group) KeysCount() int {
	G.mu.Lock()
	n := len(G.dataItems)
	G.mu.Unlock()
	return n
}

// sweep removes expired keys from the heap top, up to sweepBatch
// sweep 从堆顶开始清掉过期的键，最多清 sweepBatch 个
func (G *Group) sweep(now int64) {
	cutoff := now - G.windowNano
	for count := 0; G.sweepBatch <= 0 || count < G.sweepBatch; count++ {
		top := G.expireHeap.Peek()
		if top == nil || top.Value.accessNano > cutoff {
			return
		}
		G.expireHeap.Pop()
		delete(G.dataItems, top.Value.key)
	}
}
