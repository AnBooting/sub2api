package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsageProbeTemplates(t *testing.T) {
	claude, err := createTestPayload("claude")
	require.NoError(t, err)
	for _, v := range []any{claude, createOpenAITestPayload("gpt", false), createOpenAITestPayload("gpt", true), createOpenAIChatCompletionsTestPayload("gpt", ""), createOpenAICompactProbePayload("gpt", true)} {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		require.True(t, IsUsageProbe(b))
	}
	require.True(t, IsUsageProbe(createGeminiTestPayload("gemini-pro", "")))
	for _, provider := range []providerAdapter{providerOpenAIResponsesAdapter, providerOpenAIChatAdapter, providerAdapters[MonitorProviderGemini], providerAdapters[MonitorProviderAnthropic]} {
		b, err := provider.buildBody("model", generateChallenge().Prompt)
		require.NoError(t, err)
		require.True(t, IsUsageProbe(b))
	}
}

func TestUsageProbeBoundaries(t *testing.T) {
	for _, body := range []string{`{"messages":[{"role":"user","content":" hi "}]}`,
		`{"input":[{"role":"user","content":"hi"}]}`,
		`{"input":"你好"}`,
		`{"contents":[{"parts":[{"text":"hi"}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"HI"}]}]}`} {
		require.True(t, IsUsageProbe([]byte(body)), body)
	}
	for _, body := range []string{`{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"hi"}]}`,
		`{"messages":[{"role":"system","content":"x"},{"role":"user","content":"你好"}]}`,
		`{"system":"translate", "messages":[{"role":"user","content":"hi"}]}`,
		`{"input":"hi","previous_response_id":"resp_1"}`,
		`{"input":"hi","conversation":"abc"}`,
		`{"input":"hi","tools":[{}]}`,
		`{"input":"hi","instructions":"translate"}`,
		`{"input":"hi, can you help?"}`,
		`{"input":"你好，请翻译"}`,
		`{"contents":[{"parts":[{"text":"hi"},{"inlineData":{}}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url"}]}]}`,
		`{"messages":[{"role":"assistant","content":"hi"}]}`,
		`{"max_tokens":1,"input":"explain this"}`} {
		require.False(t, IsUsageProbe([]byte(body)), body)
	}
}

func TestUsageProbeGroupAuthSnapshot(t *testing.T) {
	svc := &APIKeyService{}
	groupID := int64(10)
	key := &APIKey{ID: 1, UserID: 2, User: &User{ID: 2, Status: StatusActive}, Status: StatusActive, GroupID: &groupID, Group: &Group{ID: groupID, Status: StatusActive, Hydrated: true, BlockProbes: true}}
	payload, err := json.Marshal(APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(context.Background(), key)})
	require.NoError(t, err)
	var cached APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &cached))
	got, used, err := svc.applyAuthCacheEntry(key.Key, &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.True(t, got.Group.BlockProbes)
}
