package app

import (
	"sync"
	"time"
)

// Clock 是可注入时钟。生产使用 RealClock（realNow + ClockOffset）；测试可注入
// FakeClock 验证 token、心跳在线/离线、授权与 ticket 有效期。
type Clock interface {
	Now() time.Time
}

// RealClock 返回真实时间加上 ClockOffset（用于 E2E 时钟偏移验收）。
type RealClock struct {
	Offset time.Duration
}

// Now 实现 Clock。
func (c RealClock) Now() time.Time { return time.Now().Add(c.Offset) }

// NewClock 返回带固定偏移的真实时钟。
func NewClock(offset time.Duration) Clock { return RealClock{Offset: offset} }

// FakeClock 是可手动推进的测试时钟，并发安全。初始时间未设置时使用当前 UTC。
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFakeClock 创建指定起点的测试时钟。
func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start.UTC()}
}

// Now 实现 Clock。
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 将时钟向前推进 d。
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Set 设置当前时间。
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t.UTC()
}

// NowUTC 返回截断到秒的 UTC 时间，中心写入时间戳与响应时间统一使用该精度。
func NowUTC(c Clock) time.Time {
	return c.Now().UTC().Truncate(time.Second)
}
