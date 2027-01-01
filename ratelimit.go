// Package ratelimit: In-process rate limits with a sliding window
// Use Group to limit each key on its own (an account, an IP), and Limiter when there is just one thing to limit
// The counts live in the RAM of this process: a restart clears them, and processes do not share them
//
// ratelimit: 进程内的滑动窗口限流
// 按键各自限流（账号、IP）用 Group，只管一个对象时用 Limiter
// 计数只放在当前进程的内存里：重启就清零，几个进程之间不共用
package ratelimit

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// processStart is the base of each time in this package
// time.Since reads the monotonic clock, so a change of the system clock does not make a limited key wait even more
//
// processStart 是这个包里计时的起点
// time.Since 用的是单调时钟，系统时间被往回拨时，受限的键不会跟着多等
var processStart = time.Now()

// sinceStart returns the nanoseconds since processStart
// sinceStart 返回从 processStart 到此刻的纳秒数
func sinceStart() int64 {
	return time.Since(processStart).Nanoseconds()
}

// checkOptions refuses a threshold and window that cannot limit as intended
// A window below 1ms comes from a missing unit: 60 means 60ns, and almost each request would pass
//
// checkOptions 拦下起不到限流作用的阈值和窗口
// 窗口不到 1 毫秒，多半是漏写单位：60 的意思是 60 纳秒，几乎每个请求都会放行
func checkOptions(threshold int, window time.Duration) error {
	if threshold <= 0 {
		return fmt.Errorf("ratelimit: threshold %d must be positive", threshold)
	}
	if window < time.Millisecond {
		return fmt.Errorf("ratelimit: window %v is below 1ms, give it a unit such as time.Second", window)
	}
	return nil
}

// Limiter accepts at most threshold requests within a sliding time window
// Rejected requests are not counted, so trying again and again does not extend the wait
//
// Limiter 在滑动的时间窗口内最多放行 threshold 次请求
// 被拒绝的请求不计数，所以反复重试不会让等待变长
type Limiter struct {
	timestamps []int64
	mu         *sync.Mutex
	threshold  int
	windowNano int64
}

// NewLimiter creates a rate limit with the given threshold and a 1-second window
// NewLimiter 创建限流器，窗口是 1 秒
func NewLimiter(threshold int) (*Limiter, error) {
	return NewLimiterWithWindow(threshold, time.Second)
}

// NewLimiterWithWindow creates a rate limit with a custom threshold and window duration
// Returns an error when the threshold is not positive, and when the window is below 1ms
//
// NewLimiterWithWindow 创建限流器，窗口长度自定
// 阈值不是正数、窗口不到 1 毫秒时返回错误
func NewLimiterWithWindow(threshold int, window time.Duration) (*Limiter, error) {
	if err := checkOptions(threshold, window); err != nil {
		return nil, err
	}
	return newLimiter(threshold, window.Nanoseconds()), nil
}

func newLimiter(threshold int, windowNano int64) *Limiter {
	return &Limiter{
		timestamps: make([]int64, 0),
		mu:         &sync.Mutex{},
		threshold:  threshold,
		windowNano: windowNano,
	}
}

// Allow checks if one more request is within the limit, and counts it when it is
// Allow 检查能否再放行一次，放行就计一次数
func (lm *Limiter) Allow() bool {
	_, ok := lm.AllowWait()
	return ok
}

// AllowWait does the same check as Allow, and a rejected request also gets how much time remains before there is room again
// It returns at once and does not sleep. The wait is the one at this moment: requests that come in between can take the room first
//
// AllowWait 跟 Allow 做同样的检查，被拒绝时还会给出再过多久才有名额
// 调用后马上返回，不会停下来等。时长按此刻计算：这段时间里别的请求可能先占掉名额
func (lm *Limiter) AllowWait() (time.Duration, bool) {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	now := sinceStart()
	cutoff := now - lm.windowNano

	// Find the first unexpired timestamp in the sorted slice
	// 时刻从早到晚排列，找到第一个还在窗口里的
	idx := sort.Search(len(lm.timestamps), func(i int) bool { return lm.timestamps[i] > cutoff })
	if idx == len(lm.timestamps) {
		lm.timestamps = lm.timestamps[:0]
	} else {
		lm.timestamps = lm.timestamps[idx:]
	}

	if len(lm.timestamps) >= lm.threshold {
		// Room comes back once the oldest accepted request slides out of the window
		// 最早放行的那次滑出窗口，就空出一个名额
		return time.Duration(lm.timestamps[0] - cutoff), false
	}

	lm.timestamps = append(lm.timestamps, now)
	return 0, true
}
