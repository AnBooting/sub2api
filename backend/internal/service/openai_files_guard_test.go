//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

type openAIFilesGuardRepo struct {
	OpenAIFileRepository
	lookups int
	err     error
}

func (r *openAIFilesGuardRepo) GetByUpstreamIDs(_ context.Context, ids []string) (files []*OpenAIFile, err error) {
	r.lookups++
	if r.err != nil {
		return nil, r.err
	}
	for _, id := range ids {
		if id == "file-a" {
			files = append(files, &OpenAIFile{UserID: 1, AccountID: 7, UpstreamFileID: id})
		}
	}
	return files, nil
}

func TestOpenAIFileUpstreamBodyCheck(t *testing.T) {
	cfg := openAIFilesTestConfig(t)
	cfg.Gateway.OpenAIFilesEnabled = true
	repo := &openAIFilesGuardRepo{}
	svc := &OpenAIGatewayService{cfg: cfg, openAIFileRepo: repo}
	official := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "k"}}
	relay := &Account{ID: 8, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "k", "base_url": "https://relay.example.com"}}
	ctx := context.Background()
	const known, unknown = `{"input":[{"File_Id":"file-a"}]}`, `{"input":[{"file_id":"file-z"}]}`

	require.Error(t, svc.checkOpenAIFileUpstreamBody(ctx, official, "", []byte(known)))
	require.Error(t, svc.checkOpenAIFileUpstreamBody(WithOpenAIFilePin(ctx, 2, 7), official, "", []byte(known)))
	require.NoError(t, svc.checkOpenAIFileUpstreamBody(WithOpenAIFilePin(ctx, 1, 7), official, "", []byte(known)))
	require.NoError(t, svc.checkOpenAIFileUpstreamBody(ctx, official, "", []byte(unknown)))
	repo.lookups = 0
	require.NoError(t, svc.checkOpenAIFileUpstreamBody(ctx, relay, "", []byte(known)))
	require.Zero(t, repo.lookups)
	// WebSocket 写帧在触碰连接之前就被拒绝（lease 为 nil）。
	var fileErr *OpenAIFileError
	require.ErrorAs(t, svc.writeOpenAIWSUpstreamPayload(ctx, official, nil, map[string]any{"input": []any{map[string]any{"file_id": "file-a"}}}), &fileErr,
		"必须是归属检查的拒绝，而不是连接不可用")
	require.Equal(t, http.StatusNotFound, fileErr.Status)

	// 引用跨越分块边界时也要发现，且放行的请求体保持完整。
	for offset := (64 << 10) - 40; offset < (64<<10)+8; offset++ {
		head := `{"model":"`
		body := head + strings.Repeat("x", offset-len(head)) + `","input":[{"file_id":"file-a"}]}`
		send := func(ctx context.Context) (*http.Response, string) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/responses", strings.NewReader(body))
			require.NoError(t, err)
			refusal, err := svc.refuseOpenAIFileUpstreamRequest(req, official)
			require.NoError(t, err)
			rest, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			return refusal, string(rest)
		}
		refusal, _ := send(ctx)
		require.NotNil(t, refusal, offset)
		require.Equal(t, http.StatusBadRequest, refusal.StatusCode)
		refusal, rest := send(WithOpenAIFilePin(ctx, 1, 7))
		require.Nil(t, refusal)
		require.True(t, rest == body)
	}
}

func TestOpenAIFileUpstreamBodyCheckWhenFilesDisabled(t *testing.T) {
	cfg := openAIFilesTestConfig(t)
	cfg.Gateway.OpenAIFilesEnabled = false
	repo := &openAIFilesGuardRepo{}
	svc := &OpenAIGatewayService{cfg: cfg, openAIFileRepo: repo}
	official := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "k"}}
	body := []byte(`{"input":[{"file_id":"file-a"}]}`)

	err := svc.checkOpenAIFileUpstreamBody(WithOpenAIFilePin(context.Background(), 1, 7), official, "", body)
	var fileErr *OpenAIFileError
	require.ErrorAs(t, err, &fileErr)
	require.Equal(t, "openai_files_disabled", fileErr.Code)

	err = svc.checkOpenAIFileUpstreamBody(WithOpenAIFilePin(context.Background(), 2, 7), official, "", body)
	require.ErrorAs(t, err, &fileErr)
	require.Equal(t, http.StatusNotFound, fileErr.Status)
	require.NoError(t, svc.checkOpenAIFileUpstreamBody(context.Background(), official, "", []byte(`{"file_id":"file-z"}`)))
	require.True(t, svc.OpenAIFileChecksActive(context.Background()))
}

func TestOpenAIFileReferenceRejectionWhenFilesDisabled(t *testing.T) {
	cfg := openAIFilesTestConfig(t)
	cfg.Gateway.OpenAIFilesEnabled = false
	svc := &OpenAIGatewayService{cfg: cfg, openAIFileRepo: &openAIFilesGuardRepo{}}
	body := []byte(`{"input":[{"file_id":"file-a"}]}`)

	err := svc.RejectOpenAIFileReferences(context.Background(), 2, "", body, "not supported")
	var fileErr *OpenAIFileError
	require.ErrorAs(t, err, &fileErr)
	require.Equal(t, http.StatusNotFound, fileErr.Status)
	err = svc.RejectOpenAIFileReferences(context.Background(), 1, "", body, "not supported")
	require.ErrorAs(t, err, &fileErr)
	require.Equal(t, "openai_files_disabled", fileErr.Code)
	require.NoError(t, svc.RejectOpenAIFileReferences(context.Background(), 1, "", []byte(`{"file_id":"file-z"}`), "not supported"))
}

// 关闭原因会发给客户端：归属表出错时不得带上数据库错误的原文。
func TestOpenAIFileWSCloseReasonHidesInternalError(t *testing.T) {
	cfg := openAIFilesTestConfig(t)
	cfg.Gateway.OpenAIFilesEnabled = true
	svc := &OpenAIGatewayService{cfg: cfg, openAIFileRepo: &openAIFilesGuardRepo{err: errors.New("pq: internal detail")}}
	official := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "k"}}
	err := svc.checkOpenAIFileUpstreamBody(context.Background(), official, "", []byte(`{"file_id":"file-a"}`))
	require.Error(t, err)
	var closeErr *OpenAIWSClientCloseError
	require.ErrorAs(t, openAIFileWSCloseError(err), &closeErr)
	require.NotContains(t, closeErr.Reason(), "internal detail")
	require.Contains(t, closeErr.Reason(), "could not be verified")
}

// 新增的 WebSocket 写入点必须走带检查的入口。
func TestOpenAIWSUpstreamWritesAreGuarded(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "openai_files.go" || name == "openai_ws_pool.go" {
			continue
		}
		source, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NotContains(t, string(source), "lease.WriteJSON", name)
	}
}

// 不挂入口钩子，直接走 passthrough 转发：首帧与后续任意事件写往上游之前都要检查。
func TestOpenAIWSPassthroughGuardsUpstreamFrames(t *testing.T) {
	const plain = `{"type":"response.create","model":"gpt-5.1","stream":false}`
	const input = `"input":[{"type":"message","role":"user","content":[{"type":"input_file","File_ID":"file-a"}]}]`
	for name, frames := range map[string][]string{
		"first frame": {`{"type":"response.create","model":"gpt-5.1","stream":false,` + input + `}`},
		"later event": {plain, `{"type":"response.steer",` + input + `}`},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cfg := passthroughLifecycleConfig()
			cfg.Gateway.OpenAIFilesEnabled = true
			upstream := newStagedPassthroughConn()
			svc := newPassthroughLifecycleService(cfg, upstream)
			svc.SetOpenAIFileRepository(&openAIFilesGuardRepo{})
			server, serverErr := startPassthroughLifecycleServer(t, ctx, svc, passthroughLifecycleAccount())
			defer server.Close()
			conn := dialPassthroughLifecycleClientWithPayload(t, server, frames[0])
			defer func() { _ = conn.CloseNow() }()
			if len(frames) > 1 {
				requirePassthroughUpstreamWrite(t, upstream, 3*time.Second)
				// 等首轮开始输出，避免触发首字超时。
				upstream.Send(`{"type":"response.output_text.delta","delta":"hi"}`)
				_, err := readPassthroughLifecycleFrame(t, conn, 3*time.Second)
				require.NoError(t, err)
				require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(frames[1])))
			}
			select {
			case err := <-serverErr:
				require.ErrorContains(t, err, "No such File object: file-a")
			case payload := <-upstream.writes:
				t.Fatalf("未经核对的文件引用到达上游：%s", payload)
			}
			require.Empty(t, upstream.writes)
		})
	}
}
