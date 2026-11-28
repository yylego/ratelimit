package ratelimit

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestGroup_StartSweepGoroutine checks that an invalid tick returns an error and does not crash the process.
// TestGroup_StartSweepGoroutine 检查无效清理间隔返回错误、不会导致进程崩溃。
func TestGroup_StartSweepGoroutine(t *testing.T) {
	gp := NewGroup(10, time.Second)
	for _, tick := range []time.Duration{0, -time.Second} {
		require.EqualError(t, gp.StartSweepGoroutine(tick), "sweep tick must be positive")
		require.Equal(t, false, gp.sweepInBackground)
		require.Nil(t, gp.sweepDone)
	}
	require.NoError(t, gp.StartSweepGoroutine(time.Second))
	t.Cleanup(gp.CloseSweepGoroutine)
	require.NoError(t, gp.StartSweepGoroutine(time.Second))
	require.EqualError(t, gp.StartSweepGoroutine(0), "sweep tick must be positive")
	require.Equal(t, true, gp.sweepInBackground)
}

// TestGroup_SweepRestart checks concurrent start/stop calls with -race.
// TestGroup_SweepRestart 配合竞态检测，检查并发启停后台清理。
func TestGroup_SweepRestart(t *testing.T) {
	gp := NewGroup(10, time.Millisecond)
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
	gp.CloseSweepGoroutine()
	gp.mu.Lock()
	require.Equal(t, false, gp.sweepInBackground)
	gp.mu.Unlock()
	gp.Allow("active")
	require.NoError(t, gp.StartSweepGoroutine(time.Millisecond))
	t.Cleanup(gp.CloseSweepGoroutine)
	require.Eventually(t, func() bool { return gp.KeysCount() == 0 }, time.Second, time.Millisecond)
}

// TestGroup_Delete checks a deleted key gets a fresh limit on its next request.
// TestGroup_Delete 检查清掉的键重新开始计数，比如重置密码后本人马上能登录。
func TestGroup_Delete(t *testing.T) {
	gp := NewGroup(2, time.Minute)
	require.True(t, gp.Allow("alice"))
	require.True(t, gp.Allow("alice"))
	require.False(t, gp.Allow("alice"))

	gp.Delete("alice")
	require.Equal(t, 0, gp.KeysCount())
	require.True(t, gp.Allow("alice"))

	gp.Delete("absent")
	require.Equal(t, 1, gp.KeysCount())
}

// TestGroup_MaxKeys checks a group at its cap rejects new keys and keeps counting the old ones.
// TestGroup_MaxKeys 检查键数满了以后新键一律拒绝、旧键照常计数，不把正在受限的旧键挤掉。
func TestGroup_MaxKeys(t *testing.T) {
	gp := NewGroup(2, time.Minute)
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
}

// TestGroup_MaxKeysSweep checks expired keys give back slots before a new key is judged.
// TestGroup_MaxKeysSweep 检查过期的键先被清掉，腾出位置再判断新键。
func TestGroup_MaxKeysSweep(t *testing.T) {
	gp := NewGroup(2, 50*time.Millisecond)
	gp.SetMaxKeys(1)
	require.True(t, gp.Allow("alice"))
	require.False(t, gp.Allow("bob"))

	time.Sleep(100 * time.Millisecond)
	require.True(t, gp.Allow("bob"))
	require.Equal(t, 1, gp.KeysCount())
}

func TestGroup_SweepBatch(t *testing.T) {
	gp := NewGroup(10, 100*time.Millisecond)
	gp.SetSweepBatch(3)

	// push 10 keys
	for i := range 10 {
		name := "k" + string(rune('A'+i))
		gp.Allow(name)
	}
	t.Log("keys count:", gp.KeysCount())
	require.Equal(t, 10, gp.KeysCount())

	// wait keys to expire
	time.Sleep(200 * time.Millisecond)

	// Each Allow sweeps at most 3 expired keys; "ping" stays fresh, so 10 expired keys go 7, 4, 1, 0
	// 每次 Allow 最多清掉 3 个过期键；"ping" 一直是新的，所以 10 个过期键依次剩 7、4、1、0
	for _, want := range []int{8, 5, 2, 1} {
		gp.Allow("ping")
		require.Equal(t, want, gp.KeysCount())
	}
}

func TestGroup_SweepGoroutine(t *testing.T) {
	gp := NewGroup(10, 100*time.Millisecond)

	// push 10 keys first (before starting goroutine, no race)
	for i := range 10 {
		name := "k" + string(rune('A'+i))
		gp.Allow(name)
	}
	t.Log("keys count:", gp.KeysCount())
	require.Equal(t, 10, gp.KeysCount())

	// start background sweep, tick 50ms
	require.NoError(t, gp.StartSweepGoroutine(50*time.Millisecond))

	// wait keys to expire + background sweep to kick in
	time.Sleep(300 * time.Millisecond)

	t.Log("keys count post background sweep:", gp.KeysCount())
	require.Equal(t, 0, gp.KeysCount())

	// close and switch back to inline sweep
	gp.CloseSweepGoroutine()

	// push new keys, should be cleaned inline now
	gp.Allow("pong")
	t.Log("keys count post close:", gp.KeysCount())
}
