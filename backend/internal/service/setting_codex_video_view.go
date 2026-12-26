package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// video_view 负载参数的运行时设置。数据库只保存管理员显式改过的项，其余沿用 config.yaml 的默认值；
// 代码中的上下限对两者都生效。接口形状与 Files 中继的设置一致。保存的实例立即生效，其他实例最迟在缓存 TTL 内读到新值。

const (
	codexVideoSettingsCacheTTL  = 10 * time.Second
	codexVideoSettingsErrorTTL  = 3 * time.Second
	codexVideoSettingsDBTimeout = 5 * time.Second
)

type cachedCodexVideoSettings struct {
	settings  config.CodexVideoViewSettings
	expiresAt time.Time
}

// CodexVideoViewSettingField 是管理接口里一个字段的完整描述。
type CodexVideoViewSettingField struct {
	Value             any    `json:"value"`
	Default           any    `json:"default"`
	Min               *int64 `json:"min"`
	Max               *int64 `json:"max"`
	Unit              string `json:"unit,omitempty"`
	Overridden        bool   `json:"overridden"`
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	Description       string `json:"description"`
}

func (s *SettingService) codexVideoDefaults() config.CodexVideoViewSettings {
	if s == nil || s.cfg == nil {
		return (&config.GatewayConfig{}).CodexVideoViewDefaults()
	}
	return s.cfg.Gateway.CodexVideoViewDefaults()
}

// loadCodexVideoOverrides 直读数据库。无法识别、越界或暂不可用的项被忽略，因此旧数据或手工改库都不会
// 突破硬上限。
func (s *SettingService) loadCodexVideoOverrides(ctx context.Context) (map[string]json.RawMessage, error) {
	overrides := map[string]json.RawMessage{}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyCodexVideoViewSettings)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return nil, fmt.Errorf("get codex video view settings: %w", err)
	}
	if err != nil || strings.TrimSpace(value) == "" {
		return overrides, nil
	}
	if err := json.Unmarshal([]byte(value), &overrides); err != nil {
		slog.Warn("failed to unmarshal codex video view settings, falling back to defaults", "error", err)
		return map[string]json.RawMessage{}, nil
	}
	var scratch config.CodexVideoViewSettings
	maps.DeleteFunc(overrides, func(name string, raw json.RawMessage) bool {
		if err := applyCodexVideoOverride(&scratch, name, raw); err != nil {
			slog.Warn("ignoring invalid codex video view setting", "error", err)
			return true
		}
		return false
	})
	return overrides, nil
}

func applyCodexVideoOverride(settings *config.CodexVideoViewSettings, name string, raw json.RawMessage) error {
	field, ok := config.CodexVideoViewFieldByName(name)
	if !ok {
		return fmt.Errorf("unknown setting %q", name)
	}
	if field.Unavailable != "" {
		return fmt.Errorf("%s cannot be changed: %s", name, field.Unavailable)
	}
	if string(raw) == "null" {
		return fmt.Errorf("%s has no value", name)
	}
	if field.Bool != nil {
		if json.Unmarshal(raw, field.Bool(settings)) != nil {
			return fmt.Errorf("%s must be true or false", name)
		}
		return nil
	}
	var value int64
	if json.Unmarshal(raw, &value) != nil {
		return fmt.Errorf("%s must be an integer between %d and %d %s", name, field.Min, field.Max, field.Unit)
	}
	if err := field.Check(value); err != nil {
		return err
	}
	*field.Int(settings) = value
	return nil
}

func (s *SettingService) resolveCodexVideoSettings(overrides map[string]json.RawMessage) config.CodexVideoViewSettings {
	settings := s.codexVideoDefaults()
	for name, raw := range overrides {
		_ = applyCodexVideoOverride(&settings, name, raw) // 已在读取或保存时校验
	}
	return settings
}

// DescribeCodexVideoViewSettings 返回每个参数的当前值、默认值与范围（直读数据库，供管理端使用）。
func (s *SettingService) DescribeCodexVideoViewSettings(ctx context.Context) (map[string]CodexVideoViewSettingField, error) {
	overrides, err := s.loadCodexVideoOverrides(ctx)
	if err != nil {
		return nil, err
	}
	current, defaults := s.resolveCodexVideoSettings(overrides), s.codexVideoDefaults()
	fields := make(map[string]CodexVideoViewSettingField, len(config.CodexVideoViewFields))
	for _, spec := range config.CodexVideoViewFields {
		_, overridden := overrides[spec.Name]
		field := CodexVideoViewSettingField{
			Unit: spec.Unit, Overridden: overridden, Description: spec.About,
			Available: spec.Unavailable == "", UnavailableReason: spec.Unavailable,
		}
		if spec.Bool != nil {
			field.Value, field.Default = *spec.Bool(&current), *spec.Bool(&defaults)
		} else {
			field.Value, field.Default = *spec.Int(&current), *spec.Int(&defaults)
			field.Min, field.Max = &spec.Min, &spec.Max
		}
		fields[spec.Name] = field
	}
	return fields, nil
}

func invalidCodexVideoSetting(message string) error {
	return infraerrors.BadRequest("INVALID_CODEX_VIDEO_VIEW_SETTING", message)
}

// UpdateCodexVideoViewSettings 合并一次部分更新：未出现的字段不变，null 恢复默认值。任何字段不合法则
// 整体不保存。
func (s *SettingService) UpdateCodexVideoViewSettings(ctx context.Context, patch map[string]json.RawMessage) error {
	if len(patch) == 0 {
		return invalidCodexVideoSetting("at least one setting is required")
	}
	s.codexVideoSettingsMu.Lock()
	defer s.codexVideoSettingsMu.Unlock()
	overrides, err := s.loadCodexVideoOverrides(ctx)
	if err != nil {
		return err
	}
	var scratch config.CodexVideoViewSettings
	for name, raw := range patch {
		if field, ok := config.CodexVideoViewFieldByName(name); ok && field.Unavailable == "" && string(raw) == "null" {
			delete(overrides, name)
			continue
		}
		if err := applyCodexVideoOverride(&scratch, name, raw); err != nil {
			return invalidCodexVideoSetting(err.Error())
		}
		overrides[name] = raw
	}
	data, err := json.Marshal(overrides)
	if err != nil {
		return fmt.Errorf("marshal codex video view settings: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyCodexVideoViewSettings, string(data)); err != nil {
		return fmt.Errorf("save codex video view settings: %w", err)
	}
	s.codexVideoSettingsCache.Store(&cachedCodexVideoSettings{
		settings: s.resolveCodexVideoSettings(overrides), expiresAt: time.Now().Add(codexVideoSettingsCacheTTL),
	})
	return nil
}

// CodexVideoViewSettingsCached 供转发热路径使用；数据库出错时沿用最近一次的值。
func (s *SettingService) CodexVideoViewSettingsCached(ctx context.Context) config.CodexVideoViewSettings {
	if s == nil || s.settingRepo == nil {
		return s.codexVideoDefaults()
	}
	load := func() *cachedCodexVideoSettings {
		cached, _ := s.codexVideoSettingsCache.Load().(*cachedCodexVideoSettings)
		return cached
	}
	if cached := load(); cached != nil && time.Now().Before(cached.expiresAt) {
		return cached.settings
	}
	// 与保存互斥，避免进行中的刷新用旧值覆盖刚保存的值。已有旧值时不等待别人的刷新。
	if prior := load(); prior == nil {
		s.codexVideoSettingsMu.Lock()
	} else if !s.codexVideoSettingsMu.TryLock() {
		return prior.settings
	}
	defer s.codexVideoSettingsMu.Unlock()
	prior := load()
	if prior != nil && time.Now().Before(prior.expiresAt) {
		return prior.settings
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexVideoSettingsDBTimeout)
	defer cancel()
	entry := &cachedCodexVideoSettings{expiresAt: time.Now().Add(codexVideoSettingsCacheTTL)}
	if overrides, err := s.loadCodexVideoOverrides(dbCtx); err == nil {
		entry.settings = s.resolveCodexVideoSettings(overrides)
	} else {
		slog.Warn("failed to get codex video view settings", "error", err)
		entry.settings, entry.expiresAt = s.codexVideoDefaults(), time.Now().Add(codexVideoSettingsErrorTTL)
		if prior != nil {
			entry.settings = prior.settings
		}
	}
	s.codexVideoSettingsCache.Store(entry)
	return entry.settings
}

// CodexVideoViewLoad 返回本实例的负载数据，只含计数。
func (s *SettingService) CodexVideoViewLoad() CodexVideoViewLoad { return s.codexVideo.load() }
