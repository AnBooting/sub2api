package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// SettingKeyOpenAIFilesSettings 存放 Files 中继的运行时覆盖值（JSON：openAIFilesOverrides）。
const SettingKeyOpenAIFilesSettings = "openai_files_settings"

const (
	// 其他实例最迟在这个时间内读到新值；保存的实例立即生效。
	openAIFilesSettingsCacheTTL  = 10 * time.Second
	openAIFilesSettingsErrorTTL  = 3 * time.Second
	openAIFilesSettingsDBTimeout = 5 * time.Second
)

// OpenAIFilesSettings 是 Files 中继影响负载的全部限制。
// 来源优先级：代码上限 > 后台保存的值 > config.yaml > 内置默认值。
type OpenAIFilesSettings struct {
	Enabled bool
	// UploadsEnabled 为 false 时只拒绝新上传，已有文件与全部检查照常。
	UploadsEnabled              bool
	MaxFileBytes                int64
	MaxConcurrentUploads        int64 // 每个实例
	MaxConcurrentUploadsPerUser int64 // 每个用户，跨实例合计
	MaxActiveFilesPerUser       int64 // 0 = 不限
	MaxActiveBytesPerUser       int64 // 0 = 不限
	DefaultExpiresAfterSeconds  int64 // 0 = 不设置
	UploadTimeoutSeconds        int64
	UploadStallTimeoutSeconds   int64
	// Unreadable 表示保存的设置读不出来，Enabled 不可信：不能据此跳过归属检查。
	Unreadable bool
}

// openAIFilesLimit 描述一个数值字段的取值范围。zeroMeans 非空时 0 是合法的特殊值，不受 min 约束。
type openAIFilesLimit struct {
	name      string
	about     string
	fallback  int64
	min, max  int64
	zeroMeans string
	field     func(*OpenAIFilesSettings) *int64
	config    func(*config.OpenAIFilesConfig) int64
}

var openAIFilesLimits = []openAIFilesLimit{
	{"max_file_bytes", "Largest accepted file in bytes.", OpenAIFileMaxBytes, 1 << 10, OpenAIFileMaxBytes, "",
		func(s *OpenAIFilesSettings) *int64 { return &s.MaxFileBytes },
		func(c *config.OpenAIFilesConfig) int64 { return c.MaxFileBytes }},
	{"max_concurrent_uploads", "Uploads in progress allowed on each instance.", 16, 1, 256, "",
		func(s *OpenAIFilesSettings) *int64 { return &s.MaxConcurrentUploads },
		func(c *config.OpenAIFilesConfig) int64 { return c.MaxConcurrentUploads }},
	{"max_concurrent_uploads_per_user", "Uploads in progress allowed per user across all instances.", 4, 1, 64, "",
		func(s *OpenAIFilesSettings) *int64 { return &s.MaxConcurrentUploadsPerUser },
		func(c *config.OpenAIFilesConfig) int64 { return c.MaxConcurrentUploadsPerUser }},
	{"max_active_files_per_user", "Files per user that are neither deleted nor expired. Files on disabled, deleted or re-pointed accounts are not counted.", 0, 1, 1_000_000, "unlimited",
		func(s *OpenAIFilesSettings) *int64 { return &s.MaxActiveFilesPerUser },
		func(c *config.OpenAIFilesConfig) int64 { return c.MaxActiveFilesPerUser }},
	{"max_active_bytes_per_user", "Total size of those files per user in bytes.", 0, 1 << 10, 1 << 50, "unlimited",
		func(s *OpenAIFilesSettings) *int64 { return &s.MaxActiveBytesPerUser },
		func(c *config.OpenAIFilesConfig) int64 { return c.MaxActiveBytesPerUser }},
	// 范围来自 OpenAI 的 expires_after.seconds。
	{"default_expires_after_seconds", "expires_after applied when the client sets none.", 0, 3600, 2_592_000, "none",
		func(s *OpenAIFilesSettings) *int64 { return &s.DefaultExpiresAfterSeconds },
		func(c *config.OpenAIFilesConfig) int64 { return c.DefaultExpiresAfterSeconds }},
	{"upload_timeout_seconds", "Time allowed for receiving one file.", 3600, 60, 21_600, "",
		func(s *OpenAIFilesSettings) *int64 { return &s.UploadTimeoutSeconds },
		func(c *config.OpenAIFilesConfig) int64 { return c.UploadTimeoutSeconds }},
	{"upload_stall_timeout_seconds", "While receiving a file, at least 64 KiB must arrive within each period of this length, or the upload is aborted.", 30, 5, 300, "",
		func(s *OpenAIFilesSettings) *int64 { return &s.UploadStallTimeoutSeconds },
		func(c *config.OpenAIFilesConfig) int64 { return c.UploadStallTimeoutSeconds }},
}

type openAIFilesSwitch struct {
	name, about string
	field       func(*OpenAIFilesSettings) *bool
}

var openAIFilesSwitches = []openAIFilesSwitch{
	{"enabled", "Whole feature. Turning it off disables Files API operations and blocks owned file references; ownership checks for registered file ids remain active. Use uploads_enabled to pause uploads only.",
		func(s *OpenAIFilesSettings) *bool { return &s.Enabled }},
	{"uploads_enabled", "Accept new uploads. Turn this off to pause the feature: existing files can still be listed, read, deleted and referenced, and ownership checks stay active.",
		func(s *OpenAIFilesSettings) *bool { return &s.UploadsEnabled }},
}

// clamp 用于不可信的已存值与配置文件：越界时收到范围内，代码上限始终有效。
func (l openAIFilesLimit) clamp(value int64) int64 {
	if value <= 0 {
		if l.zeroMeans != "" {
			return 0
		}
		return l.fallback
	}
	if value < l.min {
		return l.min
	}
	if value > l.max {
		return l.max
	}
	return value
}

func (l openAIFilesLimit) validate(value int64) error {
	if (value == 0 && l.zeroMeans != "") || (value >= l.min && value <= l.max) {
		return nil
	}
	message := fmt.Sprintf("%s must be between %d and %d", l.name, l.min, l.max)
	if l.zeroMeans != "" {
		message += fmt.Sprintf(", or 0 (%s)", l.zeroMeans)
	}
	return invalidOpenAIFilesSetting(message)
}

func invalidOpenAIFilesSetting(message string) error {
	return infraerrors.BadRequest("INVALID_OPENAI_FILES_SETTING", message)
}

// openAIFilesOverrides 只保存管理员改过的字段，其余继续跟随 config.yaml。
type openAIFilesOverrides struct {
	Switches map[string]bool  `json:"switches,omitempty"`
	Limits   map[string]int64 `json:"limits,omitempty"`
}

func (o openAIFilesOverrides) apply(settings OpenAIFilesSettings) OpenAIFilesSettings {
	for _, toggle := range openAIFilesSwitches {
		if value, ok := o.Switches[toggle.name]; ok {
			*toggle.field(&settings) = value
		}
	}
	for _, limit := range openAIFilesLimits {
		if value, ok := o.Limits[limit.name]; ok {
			*limit.field(&settings) = limit.clamp(value)
		}
	}
	return settings
}

// DefaultOpenAIFilesSettings 返回 config.yaml 给出的默认值。
func DefaultOpenAIFilesSettings(cfg *config.Config) OpenAIFilesSettings {
	var settings OpenAIFilesSettings
	var source config.OpenAIFilesConfig
	if cfg != nil {
		settings.Enabled, source = cfg.Gateway.OpenAIFilesEnabled, cfg.Gateway.OpenAIFiles
	}
	settings.UploadsEnabled = source.UploadsEnabled == nil || *source.UploadsEnabled
	for _, limit := range openAIFilesLimits {
		*limit.field(&settings) = limit.clamp(limit.config(&source))
	}
	return settings
}

// OpenAIFilesSettingField 是管理接口里一个字段的完整描述。
type OpenAIFilesSettingField struct {
	Value       any    `json:"value"`
	Default     any    `json:"default"`
	Min         *int64 `json:"min"`
	Max         *int64 `json:"max"`
	ZeroMeans   string `json:"zero_means,omitempty"`
	Overridden  bool   `json:"overridden"`
	Description string `json:"description"`
}

type cachedOpenAIFilesSettings struct {
	settings  OpenAIFilesSettings
	expiresAt time.Time
}

// openAIFilesSettingsState 是 SettingService 内的缓存。mu 串行化「读库 + 写缓存」与保存，
// 避免进行中的刷新用旧值覆盖刚保存的值。
type openAIFilesSettingsState struct {
	mu    sync.Mutex
	cache atomic.Pointer[cachedOpenAIFilesSettings]
}

func (st *openAIFilesSettingsState) store(settings OpenAIFilesSettings, ttl time.Duration) {
	st.cache.Store(&cachedOpenAIFilesSettings{settings: settings, expiresAt: time.Now().Add(ttl)})
}

// loadOpenAIFilesOverrides 返回已保存的覆盖值与其原文（没有保存过时为 nil）。
// 内容无法解析时返回 errOpenAIFilesSettingsInvalid 与原文，显式保存 enabled 即可修复。
func (s *SettingService) loadOpenAIFilesOverrides(ctx context.Context) (openAIFilesOverrides, *string, error) {
	var overrides openAIFilesOverrides
	value, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIFilesSettings)
	if errors.Is(err, ErrSettingNotFound) {
		return overrides, nil, nil
	}
	if err != nil {
		return overrides, nil, fmt.Errorf("get openai files settings: %w", err)
	}
	if strings.TrimSpace(value) == "" {
		return overrides, &value, nil
	}
	if err := json.Unmarshal([]byte(value), &overrides); err != nil {
		return openAIFilesOverrides{}, &value, fmt.Errorf("%w: %w", errOpenAIFilesSettingsInvalid, err)
	}
	return overrides, &value, nil
}

var errOpenAIFilesSettingsInvalid = errors.New("stored openai files settings are invalid")

// GetOpenAIFilesSettingsCached 返回当前生效的设置，供请求路径使用。
// 读库失败时沿用最近一次成功读到的值；没有或内容无法解析时使用 config.yaml 的默认值并标记
// Unreadable，调用方不得据此跳过归属检查。
func (s *SettingService) GetOpenAIFilesSettingsCached(ctx context.Context) OpenAIFilesSettings {
	state := &s.openAIFiles
	prior := state.cache.Load()
	if prior != nil {
		if time.Now().Before(prior.expiresAt) {
			return prior.settings
		}
		if !state.mu.TryLock() {
			return prior.settings // 已有请求在刷新
		}
	} else {
		state.mu.Lock()
	}
	defer state.mu.Unlock()
	if current := state.cache.Load(); current != nil && time.Now().Before(current.expiresAt) {
		return current.settings
	}
	// 与请求取消脱钩，避免客户端断开污染缓存。
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIFilesSettingsDBTimeout)
	defer cancel()
	overrides, _, err := s.loadOpenAIFilesOverrides(dbCtx)
	if err != nil {
		slog.Error("failed to read openai files settings", "key", SettingKeyOpenAIFilesSettings, "error", err)
		settings := DefaultOpenAIFilesSettings(s.cfg)
		settings.Unreadable = true
		if prior != nil && !errors.Is(err, errOpenAIFilesSettingsInvalid) {
			settings = prior.settings
		}
		state.store(settings, openAIFilesSettingsErrorTTL)
		return settings
	}
	settings := overrides.apply(DefaultOpenAIFilesSettings(s.cfg))
	state.store(settings, openAIFilesSettingsCacheTTL)
	return settings
}

// DescribeOpenAIFilesSettings 直读数据库，返回每个字段的当前值、默认值与范围。
func (s *SettingService) DescribeOpenAIFilesSettings(ctx context.Context) (map[string]OpenAIFilesSettingField, error) {
	overrides, _, err := s.loadOpenAIFilesOverrides(ctx)
	if err != nil && !errors.Is(err, errOpenAIFilesSettingsInvalid) {
		return nil, err
	}
	defaults := DefaultOpenAIFilesSettings(s.cfg)
	current := overrides.apply(defaults)
	fields := make(map[string]OpenAIFilesSettingField, len(openAIFilesSwitches)+len(openAIFilesLimits))
	for _, toggle := range openAIFilesSwitches {
		_, overridden := overrides.Switches[toggle.name]
		fields[toggle.name] = OpenAIFilesSettingField{
			Value: *toggle.field(&current), Default: *toggle.field(&defaults), Overridden: overridden, Description: toggle.about,
		}
	}
	for _, limit := range openAIFilesLimits {
		_, overridden := overrides.Limits[limit.name]
		fields[limit.name] = OpenAIFilesSettingField{
			Value: *limit.field(&current), Default: *limit.field(&defaults),
			Min: &limit.min, Max: &limit.max, ZeroMeans: limit.zeroMeans, Overridden: overridden, Description: limit.about,
		}
	}
	return fields, nil
}

// settingCompareAndSwapper 由支持条件更新的设置仓储实现。
type settingCompareAndSwapper interface {
	CompareAndSwap(ctx context.Context, key string, old *string, value string) (bool, error)
}

const openAIFilesSettingsUpdateAttempts = 5

// UpdateOpenAIFilesSettings 合并一次部分更新：未出现的字段不变，null 恢复为 config.yaml 的默认值。
// 任何字段不合法则整体不保存。多个实例同时修改不同字段时，条件更新失败的一方重新读取并合并。
func (s *SettingService) UpdateOpenAIFilesSettings(ctx context.Context, patch map[string]json.RawMessage) error {
	if len(patch) == 0 {
		return invalidOpenAIFilesSetting("at least one setting is required")
	}
	state := &s.openAIFiles
	state.mu.Lock()
	defer state.mu.Unlock()
	for range openAIFilesSettingsUpdateAttempts {
		overrides, stored, err := s.loadOpenAIFilesOverrides(ctx)
		if err != nil && !errors.Is(err, errOpenAIFilesSettingsInvalid) {
			return err
		}
		if enabled, ok := patch["enabled"]; err != nil && (!ok || isJSONNull(enabled)) {
			// 原来的开关已无从得知：回落到 config.yaml 的值可能悄悄关掉归属检查。
			return invalidOpenAIFilesSetting(`the stored settings are corrupted and cannot be merged; include "enabled" (true or false) in this update to replace them`)
		}
		for name, raw := range patch {
			if err := overrides.set(name, raw); err != nil {
				return err
			}
		}
		data, err := json.Marshal(overrides)
		if err != nil {
			return fmt.Errorf("marshal openai files settings: %w", err)
		}
		saved := true
		if store, ok := s.settingRepo.(settingCompareAndSwapper); ok {
			saved, err = store.CompareAndSwap(ctx, SettingKeyOpenAIFilesSettings, stored, string(data))
		} else {
			err = s.settingRepo.Set(ctx, SettingKeyOpenAIFilesSettings, string(data))
		}
		if err != nil {
			return fmt.Errorf("save openai files settings: %w", err)
		}
		if saved {
			state.store(overrides.apply(DefaultOpenAIFilesSettings(s.cfg)), openAIFilesSettingsCacheTTL)
			return nil
		}
	}
	return infraerrors.Conflict("OPENAI_FILES_SETTINGS_CONFLICT", "the settings are being changed by another request; retry")
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func (o *openAIFilesOverrides) set(name string, raw json.RawMessage) error {
	reset := isJSONNull(raw)
	for _, toggle := range openAIFilesSwitches {
		if toggle.name != name {
			continue
		}
		if reset {
			delete(o.Switches, name)
			return nil
		}
		var value bool
		if json.Unmarshal(raw, &value) != nil {
			return invalidOpenAIFilesSetting(name + " must be a boolean")
		}
		if o.Switches == nil {
			o.Switches = map[string]bool{}
		}
		o.Switches[name] = value
		return nil
	}
	for _, limit := range openAIFilesLimits {
		if limit.name != name {
			continue
		}
		if reset {
			delete(o.Limits, name)
			return nil
		}
		var value int64
		if json.Unmarshal(raw, &value) != nil {
			return invalidOpenAIFilesSetting(name + " must be an integer")
		}
		if err := limit.validate(value); err != nil {
			return err
		}
		if o.Limits == nil {
			o.Limits = map[string]int64{}
		}
		o.Limits[name] = value
		return nil
	}
	return invalidOpenAIFilesSetting(fmt.Sprintf("unknown setting %.64q", name))
}
