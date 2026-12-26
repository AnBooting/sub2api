//go:build unit

package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// memorySettingRepo 是设置表的内存实现，可被多个服务实例共享。
type memorySettingRepo struct {
	mu      sync.Mutex
	values  map[string]string
	readErr error
}

func (r *memorySettingRepo) Get(ctx context.Context, key string) (*service.Setting, error) {
	value, err := r.GetValue(ctx, key)
	if err != nil {
		return nil, err
	}
	return &service.Setting{Key: key, Value: value}, nil
}

func (r *memorySettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return "", r.readErr
	}
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *memorySettingRepo) CompareAndSwap(_ context.Context, key string, old *string, value string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, exists := r.values[key]
	if exists != (old != nil) || (exists && current != *old) {
		return false, nil
	}
	r.values[key] = value
	return true, nil
}

func (r *memorySettingRepo) Set(ctx context.Context, key, value string) error {
	return r.SetMultiple(ctx, map[string]string{key: value})
}

func (r *memorySettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *memorySettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *memorySettingRepo) GetAll(ctx context.Context) (map[string]string, error) {
	return r.GetMultiple(ctx, nil)
}

func (r *memorySettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

func (f *openAIFilesFixture) set(patch string) {
	f.t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(f.t, json.Unmarshal([]byte(patch), &fields))
	require.NoError(f.t, f.settings.UpdateOpenAIFilesSettings(context.Background(), fields))
}

func (f *openAIFilesFixture) upload(user, content string, extra ...formField) (int, string) {
	f.t.Helper()
	contentType, body := uploadForm(append([]formField{{"purpose", "user_data"}, {"file", content}}, extra...)...)
	status, _, payload := f.do(user, http.MethodPost, "/v1/files", contentType, body)
	return status, payload
}

// 运行时开关：同一个进程里开启、关闭都立即生效，关闭时与路由未注册相同。
func TestOpenAIFilesRuntimeSwitch(t *testing.T) {
	f := newOpenAIFilesFixture(t, false, filesAccount(1, "k1", officialBase))
	missing, missingHeader, missingBody := f.do("alice", http.MethodGet, "/v1/no-such-route", "", nil)
	for _, path := range []string{"/v1/files", "/files/file-1", "/v1/files/file-1/content"} {
		status, header, body := f.do("nobody", http.MethodGet, path, "", nil)
		require.Equal(t, []string{fmt.Sprint(missing), missingHeader.Get("Content-Type"), missingBody}, []string{fmt.Sprint(status), header.Get("Content-Type"), body})
	}
	f.set(`{"enabled":true}`)
	id := f.mustUpload("alice", "x")
	status, _, _ := f.do("bob", http.MethodPost, "/v1/chat/completions", "application/json", strings.NewReader(chatFileBody(id)))
	require.Equal(t, http.StatusNotFound, status, "其他入口的检查随开关一起生效")
	f.set(`{"enabled":false}`)
	status, _, _ = f.do("alice", http.MethodGet, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusNotFound, status)
	status, payload := f.respond("bob", fileInput(id))
	require.Equal(t, http.StatusNotFound, status, payload)
	require.Contains(t, payload, "No such File object: "+id)
}

func TestOpenAIFilesLimitsStateCurrentValue(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	requireLimit := func(status int, payload string, wantStatus int, code, value string) {
		t.Helper()
		require.Equal(t, wantStatus, status, payload)
		requireOpenAIErrorShape(t, payload)
		require.Equal(t, code, gjson.Get(payload, "error.code").String())
		require.Contains(t, gjson.Get(payload, "error.message").String(), value)
	}
	f.set(`{"max_file_bytes":2000}`)
	status, payload := f.upload("alice", strings.Repeat("x", 2001))
	requireLimit(status, payload, http.StatusRequestEntityTooLarge, "file_too_large", "2000")
	status, payload = f.upload("alice", strings.Repeat("x", 2000))
	require.Equal(t, http.StatusOK, status, payload)

	f.set(`{"max_active_bytes_per_user":3000}`)
	status, payload = f.upload("alice", strings.Repeat("x", 1001))
	requireLimit(status, payload, http.StatusBadRequest, "user_storage_limit", "3000")
	status, payload = f.upload("bob", strings.Repeat("x", 1001))
	require.Equal(t, http.StatusOK, status, payload, "配额按用户计算")

	f.set(`{"max_active_files_per_user":1}`)
	status, payload = f.upload("alice", "x")
	requireLimit(status, payload, http.StatusBadRequest, "user_file_limit", "limit of 1 ")
	f.repo.update(f.repo.snapshot()[0].UpstreamFileID, func(file *service.OpenAIFile) { now := time.Now(); file.ExpiresAt = &now })
	status, payload = f.upload("alice", "x")
	require.Equal(t, http.StatusOK, status, payload, "过期的文件不占配额")

	require.Len(t, f.fake.fileIDs(), 3, "被拒绝的上传不得在上游留下文件")
	require.Empty(t, f.fake.deletes)
	require.Empty(t, f.repo.leases, "占位全部释放")
	stats := f.gateway.OpenAIFilesLoadStats()
	require.Equal(t, []int64{1, 1, 1, 3, 0, 0}, []int64{stats.Rejections["file_too_large"], stats.Rejections["user_storage_limit"],
		stats.Rejections["user_file_limit"], stats.UploadsCompleted, stats.UploadsFailed, stats.UploadsInProgress})
	require.GreaterOrEqual(t, stats.UploadBytesRelayed, int64(2000+1001+1))
}

func TestOpenAIFilesConcurrentUploadLimits(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	f.set(`{"max_concurrent_uploads":2,"max_concurrent_uploads_per_user":1}`)
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	f.fake.beforeAccept = func() { started <- struct{}{}; <-release }
	results := make(chan int, 2)
	for _, user := range []string{"alice", "bob"} {
		go func() { status, _ := f.upload(user, "x"); results <- status }()
		<-started
		if user == "alice" {
			status, payload := f.upload("alice", "x")
			require.Equal(t, http.StatusTooManyRequests, status, payload)
			require.Equal(t, "user_upload_limit", gjson.Get(payload, "error.code").String())
			require.Contains(t, payload, "limit of 1 ")
		}
	}
	require.Equal(t, int64(2), f.gateway.OpenAIFilesLoadStats().UploadsInProgress)
	status, payload := f.upload("alice", "x")
	require.Equal(t, http.StatusServiceUnavailable, status, payload)
	require.Equal(t, "instance_upload_limit", gjson.Get(payload, "error.code").String())
	require.Contains(t, payload, "limit of 2 ")
	close(release)
	require.Equal(t, []int{200, 200}, []int{<-results, <-results})
	require.Eventually(t, func() bool { return f.gateway.OpenAIFilesLoadStats().UploadsInProgress == 0 }, time.Second, time.Millisecond)
	status, payload = f.upload("alice", "x")
	require.Equal(t, http.StatusOK, status, payload)
}

// 同一用户的上传全部开始之后才有一个写完：每个单独看都没超，合起来会超。
func TestOpenAIFilesQuotaHoldsUnderConcurrency(t *testing.T) {
	const uploads = 8
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	f.set(`{"max_active_bytes_per_user":1024,"max_concurrent_uploads_per_user":64,"max_concurrent_uploads":64}`)
	allStarted := make(chan struct{})
	var started atomic.Int64
	f.fake.onUploadBytes = func(int64) {
		if started.Add(1) == uploads {
			close(allStarted)
		}
		<-allStarted
	}
	codes := make(chan string, uploads)
	for range uploads {
		go func() {
			_, payload := f.upload("alice", strings.Repeat("x", 400))
			codes <- gjson.Get(payload, "error.code").String()
		}()
	}
	count := map[string]int{}
	for range uploads {
		count[<-codes]++
	}
	require.Equal(t, map[string]int{"": 2, "user_storage_limit": 6}, count)
	require.Len(t, f.repo.snapshot(), 2)
	require.Len(t, f.fake.fileIDs(), 2)
	require.Empty(t, f.fake.deletes, "超额的上传在上游受理之前就被拒绝")

	f.fake.configure(func() { f.fake.onUploadBytes = nil })
	f.set(`{"max_active_bytes_per_user":0,"max_active_files_per_user":5}`)
	for range uploads {
		go func() {
			_, payload := f.upload("alice", "x")
			codes <- gjson.Get(payload, "error.code").String()
		}()
	}
	count = map[string]int{}
	for range uploads {
		count[<-codes]++
	}
	require.Equal(t, map[string]int{"": 3, "user_file_limit": 5}, count)
}

// 进行中的上传沿用开始时的设置；下一次上传用新值。
func TestOpenAIFilesRunningUploadKeepsItsSettings(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	first := make(chan struct{})
	var once sync.Once
	f.fake.onUploadBytes = func(int64) { once.Do(func() { close(first) }) }
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	go func() {
		_ = form.WriteField("purpose", "user_data")
		part, _ := form.CreateFormFile("file", "a.bin")
		_, _ = part.Write(bytes.Repeat([]byte("x"), 64<<10))
		<-first
		f.set(`{"max_file_bytes":1024,"max_active_bytes_per_user":1024,"default_expires_after_seconds":3600}`)
		_, _ = part.Write(bytes.Repeat([]byte("x"), 64<<10))
		_ = form.Close()
		_ = writer.Close()
	}()
	status, _, payload := f.do("alice", http.MethodPost, "/v1/files", form.FormDataContentType(), reader)
	require.Equal(t, http.StatusOK, status, payload)
	require.Empty(t, f.fake.files[gjson.Get(payload, "id").String()].expiresAfter)
	status, payload = f.upload("bob", strings.Repeat("x", 1025))
	require.Equal(t, http.StatusRequestEntityTooLarge, status, payload)
}

func TestOpenAIFilesDefaultExpiry(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	expiry := func(extra ...formField) string {
		status, payload := f.upload("alice", "x", extra...)
		require.Equal(t, http.StatusOK, status, payload)
		return f.fake.files[gjson.Get(payload, "id").String()].expiresAfter
	}
	require.Empty(t, expiry())
	f.set(`{"default_expires_after_seconds":7200}`)
	require.Equal(t, "expires_after[anchor]=created_at;expires_after[seconds]=7200;", expiry())
	require.Equal(t, "expires_after[anchor]=created_at;expires_after[seconds]=3600;",
		expiry(formField{"expires_after[anchor]", "created_at"}, formField{"expires_after[seconds]", "3600"}), "客户端的值优先")
}

func TestOpenAIFilesSettingsAdminAPI(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	var audited []string
	router := gin.New()
	adminAuth := servermiddleware.AdminAuthMiddleware(func(c *gin.Context) {
		switch c.GetHeader("Authorization") {
		case "Bearer admin":
			c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: 9})
		case "":
			servermiddleware.AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authorization required")
		default:
			servermiddleware.AbortWithError(c, http.StatusForbidden, "FORBIDDEN", "Admin access required")
		}
	})
	auditLog := servermiddleware.AuditLogMiddleware(func(c *gin.Context) { audited = append(audited, c.Request.Method+" "+c.FullPath()) })
	stepUp := servermiddleware.StepUpAuthMiddleware(func(*gin.Context) {})
	RegisterAdminRoutes(router.Group("/api/v1"), &handler.Handlers{Admin: &handler.AdminHandlers{
		Account: &adminhandler.AccountHandler{}, OpenAIFiles: adminhandler.NewOpenAIFilesHandler(f.settings, f.gateway),
	}}, adminAuth, auditLog, stepUp, f.settings, nil)
	_, err := f.settings.AcceptAdminCompliance(context.Background(), service.AdminComplianceAcceptInput{
		AdminUserID: 9, Language: "en", Phrase: service.AdminComplianceAckPhraseEN})
	require.NoError(t, err)
	const path = "/api/v1/admin/settings/openai-files"
	call := func(token, method, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		status, _ := call("", method, `{"enabled":false}`)
		require.Equal(t, http.StatusUnauthorized, status)
		status, _ = call("user", method, `{"enabled":false}`)
		require.Equal(t, http.StatusForbidden, status)
	}
	require.True(t, f.gateway.OpenAIFilesEnabled(context.Background()))
	require.Empty(t, audited)

	status, payload := call("admin", http.MethodGet, "")
	require.Equal(t, http.StatusOK, status, payload)
	require.Contains(t, gjson.Get(payload, "data.settings.enabled.description").String(), "uploads_enabled")
	require.Equal(t, `[true,true,null,null,false]`, gjson.Get(payload, "data.settings.enabled|[value,default,min,max,overridden]").Raw)
	require.True(t, gjson.Get(payload, "data.settings.uploads_enabled.value").Bool())
	require.Equal(t, `[0,0,3600,2592000,"none",false]`,
		gjson.Get(payload, "data.settings.default_expires_after_seconds|[value,default,min,max,zero_means,overridden]").Raw)

	status, payload = call("admin", http.MethodPut, `{"max_file_bytes":536870913}`)
	require.Equal(t, http.StatusBadRequest, status, payload)
	require.Contains(t, payload, "536870912")
	status, payload = call("admin", http.MethodPut, `{"max_file_bytes":1024}`)
	require.Equal(t, http.StatusOK, status, payload)
	require.Equal(t, int64(1024), gjson.Get(payload, "data.settings.max_file_bytes.value").Int())
	require.Equal(t, "PUT "+path, audited[len(audited)-1])

	// 不重启即对网关生效，拒绝与失败都反映在负载数据里。
	status, _ = f.upload("alice", strings.Repeat("x", 1025))
	require.Equal(t, http.StatusRequestEntityTooLarge, status)
	f.repo.createErr, f.fake.deleteStatus = errors.New("db down"), 500
	status, _ = f.upload("alice", "x")
	require.Equal(t, http.StatusInternalServerError, status)
	_, payload = call("admin", http.MethodGet, "")
	load := gjson.Get(payload, "data.load")
	require.Equal(t, []int64{0, 0, 1, 1, 1, 0}, []int64{load.Get("uploads_in_progress").Int(), load.Get("uploads_completed").Int(), load.Get("uploads_failed").Int(),
		load.Get("rejections.file_too_large").Int(), load.Get("unrecorded_outcomes").Int(), load.Get("rejections.user_file_limit").Int()}, payload)
	require.GreaterOrEqual(t, load.Get("upload_bytes_relayed").Int(), int64(1026))
}
