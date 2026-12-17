package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatewayProbeGuardLoading(t *testing.T) {
	for _, tc := range []struct {
		name, yaml         string
		enabled, challenge bool
		words              []string
	}{
		{"defaults", "{}", true, true, []string{"hi", "你好", "hello", "ping", "Output only your specific model name with no additional text.", "You just need to output 'hi' next."}},
		{"override", `gateway: {probe_guard: {enabled: false, keywords: ["  ready  ", ""], channel_challenge: false}}`, false, false, []string{"ready"}},
		{"empty", `gateway: {probe_guard: {keywords: []}}`, true, true, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			for _, key := range []string{"ENABLED", "KEYWORDS", "CHANNEL_CHALLENGE"} {
				t.Setenv("GATEWAY_PROBE_GUARD_"+key, "")
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tc.yaml), 0600))
			t.Setenv("CONFIG_FILE", path)
			cfg, err := Load()
			require.NoError(t, err)
			require.Equal(t, tc.enabled, cfg.Gateway.ProbeGuard.Enabled)
			require.Equal(t, tc.challenge, cfg.Gateway.ProbeGuard.ChannelChallenge)
			require.ElementsMatch(t, tc.words, cfg.Gateway.ProbeGuard.Keywords)
		})
	}
}
