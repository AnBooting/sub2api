package config

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCodexVideoViewConfig(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.CodexVideoViewEnabled)
	require.Equal(t, int64(10*1024*1024), cfg.Gateway.CodexVideoViewMaxBytes)

	for value, valid := range map[int64]bool{1: true, 46 << 20: true, 46<<20 + 1: false, 0: false, -1: false} {
		resetViperWithJWTSecret(t)
		t.Setenv("GATEWAY_CODEX_VIDEO_VIEW_ENABLED", "true")
		t.Setenv("GATEWAY_CODEX_VIDEO_VIEW_MAX_BYTES", strconv.FormatInt(value, 10))
		cfg, err := Load()
		if !valid {
			require.ErrorContains(t, err, "codex_video_view_max_bytes")
			continue
		}
		require.NoError(t, err)
		require.True(t, cfg.Gateway.CodexVideoViewEnabled)
		require.Equal(t, value, cfg.Gateway.CodexVideoViewMaxBytes)
	}
}

func TestCodexVideoViewLimitsConfig(t *testing.T) {
	base := GatewayConfig{CodexVideoViewMaxBytes: CodexVideoViewDefaultMaxBytes}
	for name, tc := range map[string]struct {
		key   string
		value int64
		err   string
	}{
		"ok": {"max_fps", 10, ""}, "too high": {"max_fps", 61, "between 1 and 60"}, "unknown": {"fps", 1, "unknown key"},
		"flat key": {"inline_max_bytes", 1, "unknown key"}, "switch": {"direct_upload_enabled", 1, "unknown key"},
		"direct": {"direct_max_bytes", 512<<20 + 1, "between 1 and 536870912"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := base
			cfg.CodexVideoViewLimits = map[string]int64{tc.key: tc.value}
			err := cfg.validateCodexVideoView()
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.value, cfg.CodexVideoViewDefaults().MaxFPS)
		})
	}
}
