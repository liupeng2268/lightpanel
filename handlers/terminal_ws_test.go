package handlers

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

func TestTerminalWSRejectsNoSession(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/terminal/ws", nil)
	rec := httptest.NewRecorder()
	terminalWS(rec, req) // 无 lp_session cookie
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401，实际 %d", rec.Code)
	}
}

// 每个测试独立清空注册表，避免相互干扰。
func resetTerminalSlots(t *testing.T) {
	t.Helper()
	terminalSessions.Lock()
	terminalSessions.conns = make(map[*websocket.Conn]struct{})
	terminalSessions.Unlock()
	t.Cleanup(func() {
		terminalSessions.Lock()
		terminalSessions.conns = make(map[*websocket.Conn]struct{})
		terminalSessions.Unlock()
	})
}

func TestSessionSlotsReserveUpToLimit(t *testing.T) {
	resetTerminalSlots(t)
	// 连续占位到上限应全部成功，再多一个必须失败。
	for i := 0; i < terminalMaxSessions; i++ {
		if p := reserveSessionSlot(); p == nil {
			t.Fatalf("第 %d 个占位应成功，实际满员", i+1)
		}
	}
	if got := sessionSlotCount(); got != terminalMaxSessions {
		t.Fatalf("在册数应为 %d，实际 %d", terminalMaxSessions, got)
	}
	if p := reserveSessionSlot(); p != nil {
		releaseSessionSlot(p) // 清理，避免污染
		t.Fatal("超过上限仍占位成功")
	}
	if got := sessionSlotCount(); got != terminalMaxSessions {
		t.Fatalf("满员后再占位不应改变计数，实际 %d", got)
	}
}

func TestSessionSlotsReleaseFreesCapacity(t *testing.T) {
	resetTerminalSlots(t)
	slots := make([]*websocket.Conn, 0, terminalMaxSessions)
	for i := 0; i < terminalMaxSessions; i++ {
		slots = append(slots, reserveSessionSlot())
	}
	// 释放一个后应能再占一个，证明释放真正归还了容量。
	releaseSessionSlot(slots[0])
	if p := reserveSessionSlot(); p == nil {
		t.Fatal("释放一个槽位后应能再占位")
	}
	if got := sessionSlotCount(); got != terminalMaxSessions {
		t.Fatalf("释放再占位后计数应为 %d，实际 %d", terminalMaxSessions, got)
	}
}

func TestSessionSlotsReleaseOnlyOwnKey(t *testing.T) {
	resetTerminalSlots(t)
	c1, c2 := new(websocket.Conn), new(websocket.Conn)
	if p := reserveSessionSlot(); p == nil {
		t.Fatal("占位失败")
	} else {
		commitSessionSlot(p, c1)
	}
	if p := reserveSessionSlot(); p == nil {
		t.Fatal("占位失败")
	} else {
		commitSessionSlot(p, c2)
	}
	// 释放 c1 不能影响 c2：这是多会话与旧单会话的关键区别。
	releaseSessionSlot(c1)
	if got := sessionSlotCount(); got != 1 {
		t.Fatalf("释放一条后应剩 1 条，实际 %d", got)
	}
	if p := reserveSessionSlot(); p == nil {
		t.Fatal("释放一条后应还有空位")
	} else {
		releaseSessionSlot(p)
	}
}

func TestSessionSlotsReleaseIdempotent(t *testing.T) {
	resetTerminalSlots(t)
	c := new(websocket.Conn)
	if p := reserveSessionSlot(); p == nil {
		t.Fatal("占位失败")
	} else {
		commitSessionSlot(p, c)
	}
	releaseSessionSlot(c)
	releaseSessionSlot(c) // 重复释放不能 panic
	if got := sessionSlotCount(); got != 0 {
		t.Fatalf("重复释放后计数应为 0，实际 %d", got)
	}
}

func TestSessionSlotsConcurrentReserveNeverExceedsLimit(t *testing.T) {
	resetTerminalSlots(t)
	// 并发抢位：成功数必须恰好等于上限，不能超卖（原子性回归）。
	const contenders = 40
	var wg sync.WaitGroup
	var mu sync.Mutex
	success := 0
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p := reserveSessionSlot(); p != nil {
				mu.Lock()
				success++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if success != terminalMaxSessions {
		t.Fatalf("并发成功数应为 %d，实际 %d", terminalMaxSessions, success)
	}
	if got := sessionSlotCount(); got != terminalMaxSessions {
		t.Fatalf("并发后在册数应为 %d，实际 %d", terminalMaxSessions, got)
	}
}
