// ratelimit.go 同渠道发送令牌桶（T-N-09）：默认容量 20、速率 20 条/分钟。
// 所有队列发送（含重试、静默汇总、手动重发）共用同一渠道桶，超出配额时排队等待。
package notify

import (
	"math"
	"sync"
	"time"
)

// 默认限流参数：同一渠道 20 条/分钟（初始可突发 20 条，之后每 3 秒 1 条）。
const (
	DefaultRatePerMinute = 20
	DefaultRateBurst     = 20
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// rateLimiter 按渠道 ID 维护令牌桶。
type rateLimiter struct {
	mu         sync.Mutex
	ratePerSec float64
	burst      float64
	buckets    map[string]*tokenBucket
	now        func() time.Time
}

func newRateLimiter(perMinute, burst int) *rateLimiter {
	if perMinute <= 0 || burst <= 0 {
		return nil
	}
	return &rateLimiter{
		ratePerSec: float64(perMinute) / 60.0,
		burst:      float64(burst),
		buckets:    map[string]*tokenBucket{},
		now:        time.Now,
	}
}

// reserve 为渠道预占一个令牌，返回需要等待的时长（0 表示可立即发送）。
// 采用预约式令牌桶：不够时把令牌数扣成负数并返回补足所需的时长，保证等待时间短的任务先发。
func (r *rateLimiter) reserve(channelID string) time.Duration {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	b := r.buckets[channelID]
	if b == nil {
		b = &tokenBucket{tokens: r.burst, last: now}
		r.buckets[channelID] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(r.burst, b.tokens+elapsed*r.ratePerSec)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return 0
	}
	wait := (1 - b.tokens) / r.ratePerSec
	b.tokens--
	if wait <= 0 {
		return 0
	}
	return time.Duration(wait * float64(time.Second))
}
