//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// newVideoModeration 返回审核服务与审核接口的调用计数；画面内容含 bad 时判为违规。
func newVideoModeration(t *testing.T, mode, bad string, edit func(*ContentModerationConfig)) (*ContentModerationService, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		score := 0.0
		if bad != "" && strings.Contains(string(raw), bad) {
			score = 1
		}
		_, _ = fmt.Fprintf(w, `{"results":[{"category_scores":{"sexual":%g}}]}`, score)
	}))
	t.Cleanup(server.Close)
	cfg := defaultContentModerationConfig()
	cfg.Enabled, cfg.Mode, cfg.BaseURL, cfg.APIKeys = true, mode, server.URL, []string{"sk-test"}
	if edit != nil {
		edit(cfg)
	}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	svc := NewContentModerationService(&contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled: "true", SettingKeyContentModerationConfig: string(raw),
	}}, &contentModerationTestRepo{}, &contentModerationTestHashCache{}, nil, nil, nil, nil, nil)
	t.Cleanup(svc.Stop)
	return svc, calls
}

func (e *videoTestEnv) sendModerated(body []byte, moderation *ContentModerationService, group int64) error {
	c := newVideoTestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.180.0 (Linux 6.1; x86_64)")
	c.Set("api_key", &APIKey{ID: 1, UserID: 10})
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	body = RestoreCodexVideoHistory(c, body)
	SetCodexVideoModeration(c, moderation, func() ContentModerationCheckInput {
		return ContentModerationCheckInput{UserID: 10, GroupID: &group, Model: videoTestModel, Endpoint: "/v1/responses"}
	})
	_, err := e.svc.Forward(context.Background(), c, videoTestOAuthAccount(1), body)
	return err
}

func TestCodexVideoFramesAreModerated(t *testing.T) {
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4("mod")))
	const badFrame = "RlJBTUUx" // 第二帧

	t.Run("blocked", func(t *testing.T) {
		e := newVideoTestEnv(t)
		svc, calls := newVideoModeration(t, ContentModerationModePreBlock, badFrame, nil)
		require.NoError(t, e.sendModerated(body, svc, 1))
		require.Equal(t, int32(2), calls.Load(), "逐帧审核，不是抽检")
		sent := e.backend.lastInference(t).Raw
		require.Contains(t, sent, "video_view failed: the video was withheld by the content policy")
		for _, media := range []string{"RlJBTUUw", badFrame, "QVVESU8="} {
			require.NotContains(t, sent, media)
		}
		// 重放不重复审核，也不重复计违规。
		require.NoError(t, e.sendModerated(body, svc, 1))
		require.Equal(t, int32(2), calls.Load())
		require.Contains(t, e.backend.lastInference(t).Raw, "withheld by the content policy")
		require.Equal(t, int64(1), e.svc.codexVideoState().load().Rejections["content_moderation"])
	})
	t.Run("clean", func(t *testing.T) {
		e := newVideoTestEnv(t)
		svc, calls := newVideoModeration(t, ContentModerationModePreBlock, "", nil)
		require.NoError(t, e.sendModerated(body, svc, 1))
		require.Equal(t, int32(2), calls.Load())
		require.Contains(t, e.backend.lastInference(t).Raw, badFrame)
	})
	t.Run("cached result does not skip another group", func(t *testing.T) {
		e := newVideoTestEnv(t)
		svc, calls := newVideoModeration(t, ContentModerationModePreBlock, badFrame, func(cfg *ContentModerationConfig) {
			cfg.AllGroups, cfg.GroupIDs = false, []int64{2}
		})
		require.NoError(t, e.sendModerated(body, svc, 1))
		require.Zero(t, calls.Load(), "不在审核范围的分组")
		require.Contains(t, e.backend.lastInference(t).Raw, badFrame)
		require.NoError(t, e.sendModerated(body, svc, 2))
		require.NotContains(t, e.backend.lastInference(t).Raw, badFrame)
	})
	t.Run("observe records one sample", func(t *testing.T) {
		e := newVideoTestEnv(t)
		svc, calls := newVideoModeration(t, ContentModerationModeObserve, "RlJBTUU", nil)
		require.NoError(t, e.sendModerated(body, svc, 1))
		require.Contains(t, e.backend.lastInference(t).Raw, badFrame, "观察模式不拦截")
		require.Eventually(t, func() bool { return calls.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
		time.Sleep(50 * time.Millisecond)
		require.Equal(t, int32(1), calls.Load(), "一个视频只计一次")
	})
	t.Run("excluded account and disabled", func(t *testing.T) {
		for _, edit := range []func(*ContentModerationConfig){
			func(cfg *ContentModerationConfig) { cfg.ExcludedAccountIDs = []int64{1} },
			func(cfg *ContentModerationConfig) { cfg.Enabled = false },
		} {
			e := newVideoTestEnv(t)
			svc, calls := newVideoModeration(t, ContentModerationModePreBlock, badFrame, edit)
			require.NoError(t, e.sendModerated(body, svc, 1))
			require.Zero(t, calls.Load())
			require.Contains(t, e.backend.lastInference(t).Raw, badFrame)
		}
	})
	t.Run("no video, no context entry", func(t *testing.T) {
		svc, _ := newVideoModeration(t, ContentModerationModePreBlock, "", nil)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		SetCodexVideoModeration(c, svc, func() ContentModerationCheckInput { t.Fatal("unexpected"); return ContentModerationCheckInput{} })
	})
}
