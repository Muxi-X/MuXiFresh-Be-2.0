package logic

import (
	"sync"
	"time"
)

// legacyRPCModeTTL 控制发布窗口内降级到旧 RPC 协议的缓存时间：首次命中旧实例
// 后短时间内直接走旧协议，避免重复 Unimplemented 触发客户端熔断；过期后重新探测，
// 新实例全部上线后可自动切回新协议。
const legacyRPCModeTTL = 30 * time.Second

var legacyRPCModes = struct {
	mu    sync.Mutex
	until map[string]time.Time
}{until: make(map[string]time.Time)}

func legacyRPCModeActive(name string) bool {
	legacyRPCModes.mu.Lock()
	defer legacyRPCModes.mu.Unlock()
	until, ok := legacyRPCModes.until[name]
	if !ok {
		return false
	}
	if !time.Now().Before(until) {
		delete(legacyRPCModes.until, name)
		return false
	}
	return true
}

func markLegacyRPCMode(name string) {
	legacyRPCModes.mu.Lock()
	defer legacyRPCModes.mu.Unlock()
	legacyRPCModes.until[name] = time.Now().Add(legacyRPCModeTTL)
}

// resetLegacyRPCModesForTest 供单测隔离共享的降级状态。
func resetLegacyRPCModesForTest() {
	legacyRPCModes.mu.Lock()
	defer legacyRPCModes.mu.Unlock()
	legacyRPCModes.until = make(map[string]time.Time)
}
