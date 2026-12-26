//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type codexVideoSettingRepo struct {
	gatewayTTLSettingRepo
	err error
}

func (r *codexVideoSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return r.gatewayTTLSettingRepo.GetValue(ctx, key)
}

func codexVideoChanges(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	changes := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal([]byte(raw), &changes))
	return changes
}

func TestCodexVideoSettingsPrecedenceAndHardLimits(t *testing.T) {
	ctx := context.Background()
	cfg := videoTestConfig(t)
	cfg.Gateway.CodexVideoViewEnabled = false
	cfg.Gateway.CodexVideoViewMaxBytes = 5 << 20
	cfg.Gateway.CodexVideoViewLimits = map[string]int64{"max_fps": 12}
	repo := &codexVideoSettingRepo{}
	s := NewSettingService(repo, cfg)

	got := s.CodexVideoViewSettingsCached(ctx)
	require.False(t, got.Enabled)
	require.Equal(t, int64(5<<20), got.InlineMaxBytes, "config.yaml 提供默认值")
	require.Equal(t, int64(12), got.MaxFPS)
	require.Equal(t, int64(32), got.MaxFramesPerView, "未配置的项使用内置默认值")

	// 保存后本实例立即生效，且只覆盖提交的项。
	require.NoError(t, s.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"enabled":true,"max_fps":20}`)))
	require.NoError(t, s.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"max_frames_per_view":64}`)))
	got = s.CodexVideoViewSettingsCached(ctx)
	require.True(t, got.Enabled)
	require.Equal(t, int64(20), got.MaxFPS)
	require.Equal(t, int64(64), got.MaxFramesPerView)
	require.Equal(t, int64(5<<20), got.InlineMaxBytes)
	require.NoError(t, s.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"max_fps":null}`)))
	require.Equal(t, int64(12), s.CodexVideoViewSettingsCached(ctx).MaxFPS, "null 恢复默认值")

	// 其他实例从数据库读到同样的值；缓存过期后刷新，数据库出错时沿用旧值。
	other := NewSettingService(repo, cfg)
	require.Equal(t, int64(64), other.CodexVideoViewSettingsCached(ctx).MaxFramesPerView)
	require.NoError(t, s.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"max_frames_per_view":65}`)))
	expire := func() {
		cached, _ := other.codexVideoSettingsCache.Load().(*cachedCodexVideoSettings)
		require.LessOrEqual(t, time.Until(cached.expiresAt), 10*time.Second)
		other.codexVideoSettingsCache.Store(&cachedCodexVideoSettings{settings: cached.settings})
	}
	expire()
	require.Equal(t, int64(65), other.CodexVideoViewSettingsCached(ctx).MaxFramesPerView)
	repo.err = errors.New("db down")
	expire()
	require.Equal(t, int64(65), other.CodexVideoViewSettingsCached(ctx).MaxFramesPerView)
	repo.err = nil

	// 直接改库也不能突破硬上限。
	repo.data[SettingKeyCodexVideoViewSettings] = fmt.Sprintf(`{"inline_max_bytes":%d,"max_fps":61,"direct_max_bytes":%d,"max_result_pages":"x","nope":1,"max_views_per_request":3}`, config.CodexVideoViewHardMaxBytes+1, config.CodexVideoDirectHardMaxBytes+1)
	tampered := NewSettingService(repo, cfg).CodexVideoViewSettingsCached(ctx)
	require.Equal(t, int64(5<<20), tampered.InlineMaxBytes)
	require.Equal(t, int64(12), tampered.MaxFPS)
	require.Equal(t, int64(100<<20), tampered.DirectMaxBytes)
	require.Equal(t, int64(3), tampered.MaxViewsPerRequest, "同一条记录里的有效项仍然生效")
}

func TestCodexVideoSettingsValidation(t *testing.T) {
	ctx := context.Background()
	repo := &codexVideoSettingRepo{}
	s := NewSettingService(repo, videoTestConfig(t))
	for raw, want := range map[string]string{
		`{"max_fps":61}`:                          "max_fps must be between 1 and 60 frames per second, got 61",
		`{"max_fps":0}`:                           "between 1 and 60",
		`{"inline_max_bytes":48234497}`:           "between 1 and 48234496 bytes",
		`{"max_fps":"5"}`:                         "must be an integer between 1 and 60",
		`{"max_fps":1.5}`:                         "must be an integer",
		`{"enabled":1}`:                           "enabled must be true or false",
		`{}`:                                      "at least one setting is required",
		`{"nope":1}`:                              "unknown setting",
		`{"direct_upload_enabled":1}`:             "direct_upload_enabled must be true or false",
		`{"direct_max_bytes":536870913}`:          "between 1 and 536870912 bytes",
		`{"upload_url_ttl_seconds":3601}`:         "between 30 and 3600",
		`{"max_frames_per_view":10,"max_fps":61}`: "max_fps",
	} {
		err := s.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, raw))
		require.Equal(t, 400, infraerrors.Code(err), raw)
		require.ErrorContains(t, err, want)
		require.Empty(t, repo.data, "任何一项无效则全部不保存")
	}

	fields, err := s.DescribeCodexVideoViewSettings(ctx)
	require.NoError(t, err)
	require.Len(t, fields, len(config.CodexVideoViewFields))
	for _, spec := range config.CodexVideoViewFields {
		field := fields[spec.Name]
		require.Equal(t, spec.Unavailable == "", field.Available, spec.Name)
		require.NotEmpty(t, field.Description, spec.Name)
		if spec.Int != nil {
			require.NoError(t, spec.Check(spec.Default), spec.Name)
			require.Error(t, spec.Check(spec.Max+1))
			require.Error(t, spec.Check(spec.Min-1))
			require.Equal(t, spec.Max, *field.Max)
		}
	}
}

// 运行中的请求沿用开始时的设置；新请求立即使用新设置。
func TestCodexVideoSettingsApplyLive(t *testing.T) {
	ctx := context.Background()
	e := newVideoTestEnv(t)
	e.cfg.Gateway.CodexVideoViewEnabled = false
	settings := NewSettingService(&codexVideoSettingRepo{}, e.cfg)
	e.svc.settingService = settings
	offered := func() bool {
		_, _, err := e.send(videoTestBody(), videoTestSend{})
		require.NoError(t, err)
		return e.backend.lastInference(t).Get("input.0.tools.0.tools.2").Exists()
	}
	require.False(t, offered())
	require.NoError(t, settings.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"enabled":true,"inline_max_bytes":2097152}`)))
	require.True(t, offered(), "无需重启")
	require.Contains(t, e.backend.lastInference(t).Get("input.0.tools.0.tools.2.description").String(), "files up to 2 MiB")

	c := newVideoTestContext()
	first := e.svc.codexVideoRequestSettings(ctx, c)
	require.NoError(t, settings.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"enabled":false,"max_fps":1}`)))
	require.Equal(t, first, e.svc.codexVideoRequestSettings(ctx, c), "同一请求换号重试时设置不变")
	require.False(t, offered())

	// 负载数据由 SettingService 提供，与转发使用同一份状态。
	require.NoError(t, settings.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"enabled":true}`)))
	_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a"}`), videoTestOutput("call_1", videoTestMP4("l"))), videoTestSend{})
	require.NoError(t, err)
	load := settings.CodexVideoViewLoad()
	require.Equal(t, int64(1), load.ViewCalls)
	require.Positive(t, load.CacheBytes)
	require.Zero(t, load.InProgress+load.Waiting)
}
