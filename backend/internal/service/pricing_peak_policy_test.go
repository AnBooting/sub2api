//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestDeepSeekPeakPolicyApplies(t *testing.T) {
	var unset *PricingService
	require.Equal(t, "official", unset.deepSeekPeakPolicy().Mode)
	for _, tc := range []struct {
		policy           DeepSeekPeakPolicy
		channelID        int64
		official, manual bool
	}{
		{DeepSeekPeakPolicy{Mode: "official"}, 9, true, false},
		{DeepSeekPeakPolicy{Mode: "off"}, 9, false, false},
		{DeepSeekPeakPolicy{Mode: "all"}, 9, true, true},
		{DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{2, 9}}, 9, true, true},
		{DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{2, 9}}, 3, false, false},
	} {
		require.Equal(t, tc.official, tc.policy.applies(tc.channelID, 0, false), "%+v", tc)
		require.Equal(t, tc.manual, tc.policy.applies(tc.channelID, 0, true), "%+v", tc)
	}
}

func TestDeepSeekPeakPolicyIsolationAndValidation(t *testing.T) {
	ctx := context.Background()
	repo := &pricingSettingsRepo{values: map[string]string{SettingKeyPricingControls: `{"remote_enabled":false}`}}
	s := NewPricingService(&config.Config{}, nil)
	s.settingsRepo = repo
	require.NoError(t, s.loadControls(ctx))
	require.Equal(t, "official", s.deepSeekPeakPolicy().Mode)
	input := &DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{9}, GroupIDs: []int64{17}}
	require.NoError(t, s.UpdateControls(ctx, PricingControls{DeepSeekPeak: input}))
	input.Mode, input.ChannelIDs[0] = "off", 12
	input.GroupIDs[0] = 21
	output := s.GetControls().DeepSeekPeak
	output.Mode, output.ChannelIDs[0] = "all", 11
	output.GroupIDs[0] = 12
	want := DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{9}, GroupIDs: []int64{17}}
	require.Equal(t, want, s.deepSeekPeakPolicy())
	require.NoError(t, s.UpdateDeepseekHolidays(ctx, nil))
	require.Equal(t, want, s.deepSeekPeakPolicy())

	saved := repo.values[SettingKeyPricingControls]
	require.NoError(t, s.loadControls(ctx))
	require.Equal(t, want, s.deepSeekPeakPolicy())
	invalid := &DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{9, 9}}
	require.ErrorIs(t, s.UpdateControls(ctx, PricingControls{DeepSeekPeak: invalid}), ErrInvalidDeepSeekPeak)
	require.Equal(t, saved, repo.values[SettingKeyPricingControls])
	repo.values[SettingKeyPricingControls] = `{"deepseek_peak":{"mode":"unknown"}}`
	require.ErrorIs(t, s.loadControls(ctx), ErrInvalidDeepSeekPeak)
	require.Equal(t, want, s.deepSeekPeakPolicy())
}

func TestDeepSeekPeakPolicyConcurrentOmission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	repo := &calendarBlockingSettingsRepo{
		pricingSettingsRepo: pricingSettingsRepo{values: map[string]string{}},
		entered:             make(chan struct{}), release: make(chan struct{}),
	}
	s := NewPricingService(&config.Config{}, nil)
	s.settingsRepo = repo
	want := PricingControls{
		DeepSeekPeak:        &DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{9}},
		DeepSeekHolidays:    map[string][]string{"2026": {"2026-10-12"}},
		UpdateIntervalHours: 6,
	}
	// Hold persistence before publication, then submit an old switch-only payload.
	done := make(chan error, 2)
	go func() { done <- s.UpdateControls(ctx, want) }()
	select {
	case <-repo.entered:
	case <-ctx.Done():
		t.Fatal("policy save did not reach persistence")
	}
	started := make(chan struct{})
	go func() {
		close(started)
		done <- s.UpdateControls(ctx, PricingControls{NativeCNYEnabled: true})
	}()
	<-started
	close(repo.release)
	for range 2 {
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("concurrent updates did not finish")
		}
	}
	want.NativeCNYEnabled = true
	require.Equal(t, want, s.GetControls())
	restarted := NewPricingService(&config.Config{}, nil)
	restarted.settingsRepo = repo
	require.NoError(t, restarted.loadControls(ctx))
	require.Equal(t, want, restarted.GetControls())
}
