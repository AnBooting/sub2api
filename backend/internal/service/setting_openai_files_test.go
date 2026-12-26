//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type openAIFilesSettingRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
	err    error
	reads  int

	beforeSwap func()
}

func (r *openAIFilesSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if r.err != nil {
		return "", r.err
	}
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", ErrSettingNotFound
}

func (r *openAIFilesSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return r.err
}

func openAIFilesTestConfig(t *testing.T) *config.Config {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("JWT_SECRET", strings.Repeat("x", 32))
	cfg, err := config.Load()
	require.NoError(t, err)
	return cfg
}

func openAIFilesPatch(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	var patch map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(body), &patch))
	return patch
}

func TestOpenAIFilesSettingsPrecedence(t *testing.T) {
	ctx := context.Background()
	cfg := openAIFilesTestConfig(t)
	require.Equal(t, OpenAIFilesSettings{
		UploadsEnabled: true, MaxFileBytes: 512 << 20, MaxConcurrentUploads: 16, MaxConcurrentUploadsPerUser: 4, UploadTimeoutSeconds: 3600, UploadStallTimeoutSeconds: 30,
	}, DefaultOpenAIFilesSettings(cfg), "viper 默认值")
	require.Equal(t, DefaultOpenAIFilesSettings(cfg), DefaultOpenAIFilesSettings(&config.Config{}), "内置默认值必须与 viper 一致")

	// config.yaml 提供默认值，越界的值被收到范围内。
	cfg.Gateway.OpenAIFilesEnabled = true
	cfg.Gateway.OpenAIFiles.MaxFileBytes = 4 << 30
	cfg.Gateway.OpenAIFiles.MaxConcurrentUploads = 7
	cfg.Gateway.OpenAIFiles.MaxActiveFilesPerUser = -5
	cfg.Gateway.OpenAIFiles.DefaultExpiresAfterSeconds = 5
	repo := &openAIFilesSettingRepo{values: map[string]string{}}
	svc := NewSettingService(repo, cfg)
	got := svc.GetOpenAIFilesSettingsCached(ctx)
	require.True(t, got.Enabled)
	require.Equal(t, []int64{OpenAIFileMaxBytes, 7, 0, 3600},
		[]int64{got.MaxFileBytes, got.MaxConcurrentUploads, got.MaxActiveFilesPerUser, got.DefaultExpiresAfterSeconds})

	// 保存的值优先，并在本实例立即生效；没有改过的字段继续跟随配置。
	require.NoError(t, svc.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"enabled":false,"max_file_bytes":2048}`)))
	require.NoError(t, svc.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"max_active_files_per_user":9}`)))
	got = svc.GetOpenAIFilesSettingsCached(ctx)
	require.False(t, got.Enabled)
	require.Equal(t, []int64{2048, 7, 9}, []int64{got.MaxFileBytes, got.MaxConcurrentUploads, got.MaxActiveFilesPerUser})
	fields, err := svc.DescribeOpenAIFilesSettings(ctx)
	require.NoError(t, err)
	require.Len(t, fields, 10)
	for name, field := range fields {
		require.NotEmpty(t, field.Description, name)
	}
	file := fields["max_file_bytes"]
	require.Equal(t, []any{int64(2048), int64(OpenAIFileMaxBytes), int64(1024), int64(OpenAIFileMaxBytes), true},
		[]any{file.Value, file.Default, *file.Min, *file.Max, file.Overridden})
	require.False(t, fields["max_concurrent_uploads"].Overridden)

	// null 恢复为配置的默认值。
	require.NoError(t, svc.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"enabled":null,"max_file_bytes":null}`)))
	got = svc.GetOpenAIFilesSettingsCached(ctx)
	require.True(t, got.Enabled)
	require.Equal(t, []int64{OpenAIFileMaxBytes, 9}, []int64{got.MaxFileBytes, got.MaxActiveFilesPerUser})

	// 数据库里被直接改成越界的值时，代码上限仍然有效。
	repo.values[SettingKeyOpenAIFilesSettings] = `{"limits":{"max_file_bytes":99999999999,"max_concurrent_uploads":100000,"upload_timeout_seconds":1}}`
	got = NewSettingService(repo, cfg).GetOpenAIFilesSettingsCached(ctx)
	require.Equal(t, []int64{OpenAIFileMaxBytes, 256, 60}, []int64{got.MaxFileBytes, got.MaxConcurrentUploads, got.UploadTimeoutSeconds})
	repo.values[SettingKeyOpenAIFilesSettings] = `not json`
	broken := NewSettingService(repo, cfg)
	want := DefaultOpenAIFilesSettings(cfg)
	want.Unreadable = true
	require.Equal(t, want, broken.GetOpenAIFilesSettingsCached(ctx))
	// 原来的 enabled 已无从得知，不能悄悄回落到配置文件的值而关掉归属检查。
	for _, body := range []string{`{"uploads_enabled":false}`, `{"max_file_bytes":4096}`, `{"enabled":null}`} {
		err = broken.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, body))
		require.True(t, infraerrors.IsBadRequest(err), "%s: %v", body, err)
		require.Contains(t, infraerrors.Message(err), `include "enabled"`)
		require.Equal(t, `not json`, repo.values[SettingKeyOpenAIFilesSettings])
	}
	require.True(t, broken.GetOpenAIFilesSettingsCached(ctx).Unreadable)
	require.NoError(t, broken.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"enabled":true,"uploads_enabled":false}`)), "显式带 enabled 即可修复")
	got = broken.GetOpenAIFilesSettingsCached(ctx)
	require.Equal(t, []bool{false, true, false}, []bool{got.Unreadable, got.Enabled, got.UploadsEnabled})
}

func TestOpenAIFilesSettingsValidation(t *testing.T) {
	ctx := context.Background()
	repo := &openAIFilesSettingRepo{values: map[string]string{}}
	svc := NewSettingService(repo, openAIFilesTestConfig(t))
	for _, limit := range openAIFilesLimits {
		for _, value := range []int64{limit.min, limit.max} {
			require.NoError(t, svc.UpdateOpenAIFilesSettings(ctx, map[string]json.RawMessage{limit.name: json.RawMessage(strconv.FormatInt(value, 10))}), limit.name)
		}
		invalid := []int64{limit.min - 1, limit.max + 1, -1}
		if limit.zeroMeans != "" {
			require.NoError(t, svc.UpdateOpenAIFilesSettings(ctx, map[string]json.RawMessage{limit.name: json.RawMessage("0")}), limit.name)
			if limit.min == 1 {
				invalid = invalid[1:]
			}
		}
		for _, value := range invalid {
			err := svc.UpdateOpenAIFilesSettings(ctx, map[string]json.RawMessage{limit.name: json.RawMessage(strconv.FormatInt(value, 10))})
			require.True(t, infraerrors.IsBadRequest(err), "%s=%d: %v", limit.name, value, err)
			require.Contains(t, err.Error(), limit.name)
		}
	}
	before := repo.values[SettingKeyOpenAIFilesSettings]
	for _, body := range []string{`{}`, `{"nope":1}`, `{"enabled":"yes"}`, `{"max_file_bytes":"2048"}`, `{"max_file_bytes":2048.5}`,
		`{"max_active_files_per_user":3,"max_file_bytes":1}`} {
		require.True(t, infraerrors.IsBadRequest(svc.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, body))), body)
	}
	require.Equal(t, before, repo.values[SettingKeyOpenAIFilesSettings], "有一项不合法就整体不保存")
}

func TestOpenAIFilesSettingsReachOtherInstances(t *testing.T) {
	ctx := context.Background()
	repo := &openAIFilesSettingRepo{values: map[string]string{}}
	cfg := openAIFilesTestConfig(t)
	first, second := NewSettingService(repo, cfg), NewSettingService(repo, cfg)
	require.False(t, second.GetOpenAIFilesSettingsCached(ctx).Enabled)
	reads := repo.reads
	require.False(t, second.GetOpenAIFilesSettingsCached(ctx).Enabled)
	require.Equal(t, reads, repo.reads, "有效期内不读库")
	remaining := time.Until(second.openAIFiles.cache.Load().expiresAt)
	require.LessOrEqual(t, remaining, 10*time.Second)

	require.NoError(t, first.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"enabled":true}`)))
	expire := func() { second.openAIFiles.store(second.openAIFiles.cache.Load().settings, -time.Second) }
	expire()
	require.True(t, second.GetOpenAIFilesSettingsCached(ctx).Enabled, "缓存到期后读到其他实例保存的值")

	repo.err = errors.New("db down")
	expire()
	require.True(t, second.GetOpenAIFilesSettingsCached(ctx).Enabled, "读库失败时沿用最近的值")
}

func (r *openAIFilesSettingRepo) CompareAndSwap(_ context.Context, key string, old *string, value string) (bool, error) {
	if r.beforeSwap != nil {
		hook := r.beforeSwap
		r.beforeSwap = nil
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	current, exists := r.values[key]
	if exists != (old != nil) || (exists && current != *old) {
		return false, nil
	}
	r.values[key] = value
	return true, nil
}

// 两个实例同时改不同字段：后写的一方必须合并，而不是覆盖。
func TestOpenAIFilesSettingsConcurrentUpdatesMerge(t *testing.T) {
	ctx := context.Background()
	repo := &openAIFilesSettingRepo{values: map[string]string{}}
	cfg := openAIFilesTestConfig(t)
	first, second := NewSettingService(repo, cfg), NewSettingService(repo, cfg)
	for _, initial := range []bool{false, true} { // 键不存在与已存在两种情况
		if !initial {
			repo.values = map[string]string{}
		}
		repo.beforeSwap = func() {
			require.NoError(t, second.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"max_concurrent_uploads":3}`)))
		}
		require.NoError(t, first.UpdateOpenAIFilesSettings(ctx, openAIFilesPatch(t, `{"max_file_bytes":2048}`)))
		got := NewSettingService(repo, cfg).GetOpenAIFilesSettingsCached(ctx)
		require.Equal(t, []int64{2048, 3}, []int64{got.MaxFileBytes, got.MaxConcurrentUploads})
	}
}

type openAIFilesLeaseStub struct {
	OpenAIFileRepository
	released int
}

func (s *openAIFilesLeaseStub) ReleaseUploadLease(context.Context, int64) error {
	s.released++
	return nil
}

type openAIFilesDrainUpstream struct{ HTTPUpstream }

func (openAIFilesDrainUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	go func() { _, _ = io.Copy(io.Discard, req.Body) }()
	<-req.Context().Done()
	_ = req.Body.Close()
	return nil, req.Context().Err()
}

// 客户端一直缓慢发送：到达时限后中止，上游得不到完整请求。
func TestOpenAIFileUploadTimeout(t *testing.T) {
	repo := &openAIFilesLeaseStub{}
	svc := &OpenAIGatewayService{cfg: openAIFilesTestConfig(t), openAIFileRepo: repo, httpUpstream: openAIFilesDrainUpstream{}}
	account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Credentials: map[string]any{"api_key": "k"}}
	settings := DefaultOpenAIFilesSettings(svc.cfg)
	settings.UploadTimeoutSeconds = 1
	require.True(t, svc.openAIFilesLoad.tryStart(1))
	upload := &OpenAIFileUpload{service: svc, settings: settings, leaseID: 5}

	reader, writer := io.Pipe()
	go func() {
		_, _ = io.WriteString(writer, "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\n\r\n")
		for {
			if _, err := writer.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	defer func() { _ = reader.Close() }()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/files", nil)
	_, err := upload.Send(context.Background(), c, account, "multipart/form-data; boundary=b", reader)
	upload.Close(context.Background())

	var fileErr *OpenAIFileError
	require.ErrorAs(t, err, &fileErr)
	require.Equal(t, http.StatusRequestTimeout, fileErr.Status)
	require.Contains(t, fileErr.Message, "1 seconds")
	stats := svc.OpenAIFilesLoadStats()
	require.Equal(t, int64(1), stats.Rejections["upload_timeout"])
	require.Zero(t, stats.UploadsInProgress)
	require.Zero(t, stats.UnrecordedOutcomes, "请求不完整，上游不会有文件")
	require.Equal(t, 1, repo.released)
}

type pacedReader struct {
	delay time.Duration
	size  int
}

func (r pacedReader) Read(p []byte) (int, error) {
	time.Sleep(r.delay)
	return min(r.size, len(p)), nil
}

// 停滞上限按每个窗口收到的字节数判定：持续滴流的客户端也要中止，速率足够的不受影响。
func TestOpenAIFileBodyMinimumRate(t *testing.T) {
	read := func(size int) (*openAIFileBody, error) {
		body := &openAIFileBody{src: pacedReader{delay: 10 * time.Millisecond, size: size}, abort: func() {}, window: 500 * time.Millisecond}
		buf := make([]byte, openAIFileStallMinBytes)
		for start := time.Now(); time.Since(start) < 1500*time.Millisecond; {
			if _, err := body.Read(buf); err != nil {
				return body, err
			}
		}
		return body, nil
	}
	slow, err := read(1)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.True(t, slow.stalled.Load())
	steady, err := read(openAIFileStallMinBytes / 4)
	require.NoError(t, err)
	require.False(t, steady.stalled.Load())
}
