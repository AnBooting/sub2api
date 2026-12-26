package service

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"golang.org/x/sync/singleflight"
)

// codexVideoState 是 video_view 的进程内状态，零值可用。生产环境中由 SettingService 持有，使管理接口
// 无需改动依赖装配即可读取负载数据。results 只在内存中保存工具结果。
type codexVideoState struct {
	results sessionMemoryCache
	limiter codexVideoLimiter
	uploads singleflight.Group // 键为用户、账号与内容摘要
	direct  codexVideoLimiter  // 直传名额，与上面的视频步骤分开计
	pacer   codexVideoPacer

	bytesRestored atomic.Int64
	bytesUploaded atomic.Int64
	uploaded      atomic.Int64
	viewCalls     atomic.Int64
	cacheHits     atomic.Int64
	failures      atomic.Int64

	directUploads  atomic.Int64
	directBytes    atomic.Int64
	directFailures atomic.Int64

	rejectedMu sync.Mutex
	rejected   map[string]int64
}

// CodexVideoViewLoad 是单个实例自启动以来的计数与当前占用。
type CodexVideoViewLoad struct {
	Instance      string `json:"instance"`
	InProgress    int64  `json:"in_progress"`
	Waiting       int64  `json:"waiting"`
	CacheBytes    int64  `json:"cache_bytes"`
	CacheEntries  int64  `json:"cache_entries"`
	BytesRestored int64  `json:"bytes_restored"`
	BytesUploaded int64  `json:"bytes_uploaded"`
	Uploads       int64  `json:"uploads"`
	ViewCalls     int64  `json:"view_calls"`
	CacheHits     int64  `json:"cache_hits"`
	Failures      int64  `json:"failures"`

	DirectInProgress int64 `json:"direct_in_progress"`
	DirectWaiting    int64 `json:"direct_waiting"`
	DirectUploads    int64 `json:"direct_uploads"`  // 完成的直传
	DirectBytes      int64 `json:"direct_bytes"`    // 收到的字节，含未完成的直传
	DirectFailures   int64 `json:"direct_failures"` // 开始接收之后失败的直传

	Rejections map[string]int64 `json:"rejections"` // 键为起作用的参数名
}

func (v *codexVideoState) load() CodexVideoViewLoad {
	load := CodexVideoViewLoad{
		BytesRestored: v.bytesRestored.Load(), BytesUploaded: v.bytesUploaded.Load(), Uploads: v.uploaded.Load(),
		ViewCalls: v.viewCalls.Load(), CacheHits: v.cacheHits.Load(), Failures: v.failures.Load(),
		DirectUploads: v.directUploads.Load(), DirectBytes: v.directBytes.Load(), DirectFailures: v.directFailures.Load(),
		Rejections: map[string]int64{},
	}
	load.Instance, _ = os.Hostname()
	load.InProgress, load.Waiting = v.limiter.counts()
	load.DirectInProgress, load.DirectWaiting = v.direct.counts()
	v.results.mu.Lock()
	load.CacheBytes, load.CacheEntries = int64(v.results.bytes), int64(len(v.results.entries))
	v.results.mu.Unlock()
	v.rejectedMu.Lock()
	defer v.rejectedMu.Unlock()
	for name, count := range v.rejected {
		load.Rejections[name] = count
	}
	return load
}

func (v *codexVideoState) reject(limit string) {
	v.rejectedMu.Lock()
	defer v.rejectedMu.Unlock()
	if v.rejected == nil {
		v.rejected = map[string]int64{}
	}
	v.rejected[limit]++
}

// applyLimits 使缓存上限立即生效；调低时从最久未用的条目开始淘汰。
func (v *codexVideoState) applyLimits(settings config.CodexVideoViewSettings) {
	c := &v.results
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes, c.maxEntries = int(settings.ResultCacheMaxBytes), int(settings.ResultCacheMaxEntries)
	c.initLocked()
	for c.lru.Len() > 0 && (c.bytes > c.maxBytes || len(c.entries) > c.maxEntries) {
		c.removeLocked(c.lru.Back())
	}
}

func (s *OpenAIGatewayService) codexVideoState() *codexVideoState {
	if s.settingService != nil {
		return &s.settingService.codexVideo
	}
	return &s.codexVideo
}

func (s *OpenAIGatewayService) codexVideoSettings(ctx context.Context) config.CodexVideoViewSettings {
	if s.settingService != nil {
		return s.settingService.CodexVideoViewSettingsCached(ctx)
	}
	if s.cfg == nil {
		return config.CodexVideoViewSettings{}
	}
	return s.cfg.Gateway.CodexVideoViewDefaults()
}

// codexVideoLimiter 限制同时进行的视频步骤。上限随每次调用传入，因此设置变更对新请求立即生效。
type codexVideoLimiter struct {
	mu      sync.Mutex
	total   int64
	users   map[int64]int64
	waiting int64
	changed chan struct{} // 有名额释放时关闭
}

func (l *codexVideoLimiter) counts() (inProgress, waiting int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total, l.waiting
}

// acquire 等待名额。ctx 先结束时返回造成等待的参数名。
func (l *codexVideoLimiter) acquire(ctx context.Context, userID int64, settings config.CodexVideoViewSettings) (release func(), limit string) {
	l.mu.Lock()
	l.waiting++
	defer func() {
		l.waiting--
		l.mu.Unlock()
	}()
	for {
		if l.users == nil {
			l.users, l.changed = map[int64]int64{}, make(chan struct{})
		}
		switch {
		case l.users[userID] >= settings.MaxConcurrentPerUser:
			limit = "max_concurrent_per_user"
		case l.total >= settings.MaxConcurrentPerInstance:
			limit = "max_concurrent_per_instance"
		default:
			l.total++
			l.users[userID]++
			return func() { l.release(userID) }, ""
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			l.mu.Lock()
			return nil, limit
		case <-changed:
			l.mu.Lock()
		}
	}
}

func (l *codexVideoLimiter) release(userID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.users[userID]--; l.users[userID] <= 0 {
		delete(l.users, userID)
	}
	close(l.changed)
	l.changed = make(chan struct{})
}

// codexVideoSlot 是一个可由多方共同持有的名额，最后一方放开时才归还。
type codexVideoSlot struct {
	holders atomic.Int64
	release func()
}

func (s *codexVideoSlot) hold() (release func()) {
	if s == nil {
		return func() {}
	}
	s.holders.Add(1)
	return sync.OnceFunc(func() {
		if s.holders.Add(-1) == 0 {
			s.release()
		}
	})
}

type codexVideoCached struct {
	output    json.RawMessage
	expiresAt time.Time
}

func (v codexVideoCached) sessionExpiresAt() time.Time           { return v.expiresAt }
func (v codexVideoCached) sessionCost() int                      { return len(v.output) }
func (v codexVideoCached) cloneSessionValue() sessionMemoryValue { return v }
