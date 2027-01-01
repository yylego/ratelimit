package ratelimit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/yylego/rese"
)

// TestLimiter_Allow checks the default 1-second window: 100 requests pass, and there is room again once it slides past.
// TestLimiter_Allow 检查默认的 1 秒窗口：放行 100 次，窗口滑过去之后重新放行。
func TestLimiter_Allow(t *testing.T) {
	lm := rese.P1(NewLimiter(100))

	for range 100 {
		require.True(t, lm.Allow())
	}
	require.False(t, lm.Allow())

	time.Sleep(time.Second + 50*time.Millisecond)
	require.True(t, lm.Allow())
}

// TestLimiter_AllowWait checks that trying again while rejected does not extend the wait.
// TestLimiter_AllowWait 检查被拒绝以后反复重试，不会让等待变长。
func TestLimiter_AllowWait(t *testing.T) {
	lm := rese.P1(NewLimiterWithWindow(2, 200*time.Millisecond))
	require.True(t, lm.Allow())
	require.True(t, lm.Allow())

	wait1, ok := lm.AllowWait()
	require.False(t, ok)
	require.LessOrEqual(t, wait1, 200*time.Millisecond)

	time.Sleep(50 * time.Millisecond)
	wait2, ok := lm.AllowWait()
	require.False(t, ok)
	require.LessOrEqual(t, wait2, wait1-50*time.Millisecond)

	time.Sleep(wait2)
	require.True(t, lm.Allow())
}
