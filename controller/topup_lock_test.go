package controller

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// waitOrFail 等 done 关闭；超时说明有协程卡在订单锁上。
func waitOrFail(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("stuck on the order lock: %s", what)
	}
}

// 订单锁：同一个订单号的回调一个接一个处理；三个以上重叠时（Stripe 重发、几次部分退款的事件挤在一起）
// 不会有人永远卡住，也不会有两个同时进去；用完之后锁不留在表里。
func TestOrderLockUnderContention(t *testing.T) {
	const keys, workers, rounds = 3, 12, 300
	var inside [keys]int32
	var violations int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := 0; i < rounds; i++ {
					k := (w + i) % keys
					tradeNo := fmt.Sprintf("lock_test_%d", k)
					LockOrder(tradeNo)
					if atomic.AddInt32(&inside[k], 1) != 1 {
						atomic.AddInt32(&violations, 1)
					}
					runtime.Gosched()
					atomic.AddInt32(&inside[k], -1)
					UnlockOrder(tradeNo)
				}
			}(w)
		}
		wg.Wait()
	}()
	waitOrFail(t, done, "contended lock and unlock")
	require.Zero(t, atomic.LoadInt32(&violations), "two callbacks were inside the same order at once")
	orderLocksMu.Lock()
	remaining := len(orderLocks)
	orderLocksMu.Unlock()
	require.Zero(t, remaining, "locks must not be left in the table once nobody holds or waits for them")
}

// 三个回调先后到达同一个订单：第一个拿着锁，后两个在等。它们依次拿到锁，谁也不会被落下。
// （原来的写法里，第一个解锁时把锁从表里删掉，第二个解锁时找不到这把锁，第三个就永远等下去。）
func TestOrderLockHandsOverToEveryWaiter(t *testing.T) {
	const tradeNo = "lock_handover"
	LockOrder(tradeNo)
	order := make(chan int, 2)
	finished := make(chan struct{})
	var wg sync.WaitGroup
	for i := 1; i <= 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			LockOrder(tradeNo)
			order <- i
			UnlockOrder(tradeNo)
		}(i)
	}
	go func() {
		wg.Wait()
		close(finished)
	}()
	// 等两个协程都排上队。
	require.Eventually(t, func() bool {
		orderLocksMu.Lock()
		defer orderLocksMu.Unlock()
		return orderLocks[tradeNo] != nil && orderLocks[tradeNo].refs == 3
	}, 10*time.Second, time.Millisecond)

	// 这期间别的订单不受影响。
	other := make(chan struct{})
	go func() {
		LockOrder("lock_other")
		UnlockOrder("lock_other")
		close(other)
	}()
	waitOrFail(t, other, "another order while this one is held")

	UnlockOrder(tradeNo)
	waitOrFail(t, finished, "the waiters after the first holder unlocked")
	require.Len(t, order, 2)
	orderLocksMu.Lock()
	_, left := orderLocks[tradeNo]
	orderLocksMu.Unlock()
	require.False(t, left)

	// 之后同一个订单号可以照常再锁。
	again := make(chan struct{})
	go func() {
		LockOrder(tradeNo)
		UnlockOrder(tradeNo)
		close(again)
	}()
	waitOrFail(t, again, "locking the same order again")
}
