package ratelimit

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/yylego/rese"
)

// TestGroup_Allow checks each key has its own limit, with concurrent requests on both keys.
// TestGroup_Allow 检查每个键各自限流，两个键上都有并发的请求。
func TestGroup_Allow(t *testing.T) {
	gp := rese.P1(NewGroup(500, time.Minute))

	var acceptedA, acceptedB atomic.Int64
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				if gp.Allow("name_a") {
					acceptedA.Add(1)
				}
				if gp.Allow("name_b") {
					acceptedB.Add(1)
				}
			}
		})
	}
	wg.Wait()

	require.Equal(t, int64(500), acceptedA.Load())
	require.Equal(t, int64(500), acceptedB.Load())
	require.Equal(t, 2, gp.KeysCount())
}

// TestGroup_AllowWait checks a rejected request gets the wait, and waiting that much gives room again.
// TestGroup_AllowWait 检查被拒绝时给出要等多久，等够以后确实放行。
func TestGroup_AllowWait(t *testing.T) {
	gp := rese.P1(NewGroup(2, 200*time.Millisecond))

	wait, ok := gp.AllowWait("alice")
	require.True(t, ok)
	require.Zero(t, wait)

	time.Sleep(50 * time.Millisecond)
	require.True(t, gp.Allow("alice"))

	// The first request leaves the window ahead of the second one, so the wait is below the whole window
	// 第一次比第二次先滑出窗口，所以不用等满整个窗口
	wait, ok = gp.AllowWait("alice")
	require.False(t, ok)
	require.Greater(t, wait, time.Duration(0))
	require.LessOrEqual(t, wait, 150*time.Millisecond)

	time.Sleep(wait)
	require.True(t, gp.Allow("alice"))

	// A new key rejected at the cap waits for the tracked key to expire
	// 键数满员时拒绝的新键，要等已有的键过期
	gp.SetMaxKeys(1)
	wait, ok = gp.AllowWait("bob")
	require.False(t, ok)
	require.Greater(t, wait, time.Duration(0))
	require.LessOrEqual(t, wait, 200*time.Millisecond)

	time.Sleep(wait)
	require.True(t, gp.Allow("bob"))
}

// TestGroup_Delete checks a deleted key gets a fresh limit on its next request.
// TestGroup_Delete 检查清掉的键重新开始计数，比如重置密码后本人马上能登录。
func TestGroup_Delete(t *testing.T) {
	gp := rese.P1(NewGroup(2, time.Minute))
	require.True(t, gp.Allow("alice"))
	require.True(t, gp.Allow("alice"))
	require.False(t, gp.Allow("alice"))

	gp.Delete("alice")
	require.Equal(t, 0, gp.KeysCount())
	require.True(t, gp.Allow("alice"))

	gp.Delete("absent")
	require.Equal(t, 1, gp.KeysCount())
}

// TestGroup_SetMaxKeys checks a group at its cap rejects new keys and keeps counting the old ones.
// TestGroup_SetMaxKeys 检查键数满了以后新键一律拒绝、旧键照常计数，不把正在受限的旧键挤掉。
func TestGroup_SetMaxKeys(t *testing.T) {
	t.Run("case-1", func(t *testing.T) {
		gp := rese.P1(NewGroup(2, time.Minute))
		gp.SetMaxKeys(2)
		require.True(t, gp.Allow("alice"))
		require.True(t, gp.Allow("bob"))

		require.False(t, gp.Allow("dave"))
		require.Equal(t, 2, gp.KeysCount())

		require.True(t, gp.Allow("alice"))
		require.False(t, gp.Allow("alice"))

		gp.Delete("bob")
		require.True(t, gp.Allow("dave"))
		require.Equal(t, 2, gp.KeysCount())
	})

	// Expired keys give back slots before a new key is judged
	// 过期的键先被清掉，腾出位置再判断新键
	t.Run("case-2", func(t *testing.T) {
		gp := rese.P1(NewGroup(2, 50*time.Millisecond))
		gp.SetMaxKeys(1)
		require.True(t, gp.Allow("alice"))
		require.False(t, gp.Allow("bob"))

		time.Sleep(100 * time.Millisecond)
		require.True(t, gp.Allow("bob"))
		require.Equal(t, 1, gp.KeysCount())
	})

	// The same goes with a background sweep that is an hour ahead of its next tick
	// 后台清扫的下一次还很远时也一样
	t.Run("case-3", func(t *testing.T) {
		gp := rese.P1(NewGroup(2, 50*time.Millisecond))
		gp.SetMaxKeys(1)
		require.NoError(t, gp.StartSweepGoroutine(time.Hour))
		t.Cleanup(gp.CloseSweepGoroutine)
		require.True(t, gp.Allow("alice"))

		time.Sleep(100 * time.Millisecond)
		require.True(t, gp.Allow("bob"))
		require.Equal(t, 1, gp.KeysCount())
	})
}

// TestGroup_SetSweepBatch checks how many expired keys one Allow removes, with and without a cap.
// TestGroup_SetSweepBatch 检查一次 Allow 清掉几个过期的键，设上限和不设上限各看一遍。
func TestGroup_SetSweepBatch(t *testing.T) {
	t.Run("case-1", func(t *testing.T) {
		gp := rese.P1(NewGroup(10, 100*time.Millisecond))
		gp.SetSweepBatch(3)
		for i := range 10 {
			require.True(t, gp.Allow(strconv.Itoa(i)))
		}
		require.Equal(t, 10, gp.KeysCount())

		time.Sleep(200 * time.Millisecond)

		// 10 expired keys go 7, 4, 1, 0, and "ping" itself adds one
		// 10 个过期的键依次剩 7、4、1、0，再加上 "ping" 自己
		gp.Allow("ping")
		require.Equal(t, 8, gp.KeysCount())
		gp.Allow("ping")
		require.Equal(t, 5, gp.KeysCount())
		gp.Allow("ping")
		require.Equal(t, 2, gp.KeysCount())
		gp.Allow("ping")
		require.Equal(t, 1, gp.KeysCount())
	})

	// Zero means no cap: one Allow removes each expired key
	// 零表示不设上限：一次 Allow 就把过期的键全部清掉
	t.Run("case-2", func(t *testing.T) {
		gp := rese.P1(NewGroup(10, 100*time.Millisecond))
		gp.SetSweepBatch(0)
		for i := range 10 {
			require.True(t, gp.Allow(strconv.Itoa(i)))
		}

		time.Sleep(200 * time.Millisecond)
		gp.Allow("ping")
		require.Equal(t, 1, gp.KeysCount())
	})
}

// TestGroup_StartSweepGoroutine checks the background goroutine removes expired keys with no requests coming in, and can be restarted.
// TestGroup_StartSweepGoroutine 检查没有请求进来时，后台协程也会清掉过期的键，并且关掉以后能再次启动。
func TestGroup_StartSweepGoroutine(t *testing.T) {
	t.Run("case-1", func(t *testing.T) {
		gp := rese.P1(NewGroup(10, 50*time.Millisecond))
		require.NoError(t, gp.StartSweepGoroutine(10*time.Millisecond))
		t.Cleanup(gp.CloseSweepGoroutine)

		require.True(t, gp.Allow("alice"))
		require.Equal(t, 1, gp.KeysCount())
		require.Eventually(t, func() bool { return gp.KeysCount() == 0 }, 5*time.Second, 10*time.Millisecond)
	})

	// Concurrent start and close, checked with -race
	// 并发地启动和关闭，配合竞态检测
	t.Run("case-2", func(t *testing.T) {
		gp := rese.P1(NewGroup(10, 50*time.Millisecond))
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for range 100 {
					require.NoError(t, gp.StartSweepGoroutine(time.Millisecond))
					gp.CloseSweepGoroutine()
				}
			})
		}
		wg.Wait()

		require.True(t, gp.Allow("alice"))
		require.NoError(t, gp.StartSweepGoroutine(time.Millisecond))
		t.Cleanup(gp.CloseSweepGoroutine)
		require.Eventually(t, func() bool { return gp.KeysCount() == 0 }, 5*time.Second, 10*time.Millisecond)
	})
}
