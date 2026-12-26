//go:build unit

package routes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// ---- 假 api.openai.com ----

type fakeOpenAIFile struct {
	key, filename, purpose, mime string
	bytes                        int64
	sha256                       string
	expiresAfter                 string
}

type fakeOpenAIResponseCall struct{ key, body string }

type fakeOpenAI struct {
	*httptest.Server
	t *testing.T

	mu        sync.Mutex
	files     map[string]*fakeOpenAIFile
	seq       int
	responses []fakeOpenAIResponseCall
	deletes   []string
	uploads   int

	onUploadBytes  func(total int64)
	beforeAccept   func()
	uploadStatus   int
	contentHandler http.HandlerFunc
	responseStatus map[string]int
	deleteStatus   int
	// rawUploadResponse 非空时收完上传后把它原样写到连接上，模拟无法解析的应答。
	rawUploadResponse string
	// lastPoolID 是最近一次请求使用的连接池标识（HTTPUpstream 的账号参数）。
	lastPoolID atomic.Int64
}

func newFakeOpenAI(t *testing.T) *fakeOpenAI {
	f := &fakeOpenAI{t: t, files: map[string]*fakeOpenAIFile{}, responseStatus: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/files", f.upload)
	mux.HandleFunc("GET /v1/files", func(w http.ResponseWriter, r *http.Request) {
		t.Error("上游文件列表包含其他租户的文件，不得被请求")
	})
	mux.HandleFunc("GET /v1/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		if f.lookup(w, r) != nil {
			fmt.Fprintf(w, `{"id":%q,"object":"file","from":"upstream"}`, r.PathValue("id"))
		}
	})
	mux.HandleFunc("GET /v1/files/{id}/content", func(w http.ResponseWriter, r *http.Request) {
		if f.lookup(w, r) != nil {
			f.contentHandler(w, r)
		}
	})
	mux.HandleFunc("DELETE /v1/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f.mu.Lock()
		f.deletes = append(f.deletes, id)
		status := f.deleteStatus
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"message":"try later","type":"server_error","param":null,"code":null}}`)
			return
		}
		if f.lookup(w, r) == nil {
			return
		}
		f.mu.Lock()
		delete(f.files, id)
		f.mu.Unlock()
		fmt.Fprintf(w, `{"id":%q,"object":"file","deleted":true}`, id)
	})
	mux.HandleFunc("POST /v1/responses", f.respond)
	mux.HandleFunc("POST /v1/chat/completions", f.respond)
	mux.HandleFunc("POST /v1/responses/input_tokens", f.respond)
	mux.HandleFunc("POST /v1/responses/compact", f.respond)
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func (f *fakeOpenAI) lookup(w http.ResponseWriter, r *http.Request) *fakeOpenAIFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	file := f.files[r.PathValue("id")]
	if file == nil || file.key != bearer(r) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"message":"No such File object","type":"invalid_request_error","param":"id","code":null}}`)
		return nil
	}
	return file
}

// configure 在锁内修改行为：被网关提前中止的上传，其处理协程可能仍在运行。
func (f *fakeOpenAI) configure(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeOpenAI) upload(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.uploads++
	status, onUploadBytes, beforeAccept, raw := f.uploadStatus, f.onUploadBytes, f.beforeAccept, f.rawUploadResponse
	f.mu.Unlock()
	if raw != "" {
		_, _ = io.Copy(io.Discard, r.Body)
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_, _ = io.WriteString(conn, raw)
			_ = conn.Close()
		}
		return
	}
	if status != 0 {
		// 与真实上游一样，不等请求体收完就应答。
		_ = http.NewResponseController(w).EnableFullDuplex()
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"message":"storage quota exceeded","type":"invalid_request_error","param":"file","code":"quota"}}`)
		return
	}
	reader, err := r.MultipartReader()
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	file := &fakeOpenAIFile{key: bearer(r)}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return // 请求体不完整：真实上游不会存下文件
		}
		if part.FormName() != "file" {
			value, _ := io.ReadAll(part)
			if part.FormName() == "purpose" {
				file.purpose = string(value)
			} else {
				file.expiresAfter += part.FormName() + "=" + string(value) + ";"
			}
			continue
		}
		file.filename, file.mime = part.FileName(), part.Header.Get("Content-Type")
		digest, buf := sha256.New(), make([]byte, 64<<10)
		for {
			n, err := part.Read(buf)
			_, _ = digest.Write(buf[:n])
			file.bytes += int64(n)
			if onUploadBytes != nil && n > 0 {
				onUploadBytes(file.bytes)
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return
			}
		}
		file.sha256 = hex.EncodeToString(digest.Sum(nil))
	}
	if beforeAccept != nil {
		beforeAccept()
	}
	f.mu.Lock()
	f.seq++
	seq := f.seq
	id := fmt.Sprintf("file-%s%d", file.key, seq)
	f.files[id] = file
	f.mu.Unlock()
	fmt.Fprintf(w, `{"id":%q,"object":"file","bytes":%d,"created_at":%d,"expires_at":null,"filename":%q,"purpose":%q,"status":"processed"}`,
		id, file.bytes, 1_700_000_000+seq, file.filename, file.purpose)
}

func (f *fakeOpenAI) respond(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.responses = append(f.responses, fakeOpenAIResponseCall{key: bearer(r), body: string(body)})
	status := f.responseStatus[bearer(r)]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		if status == http.StatusBadRequest {
			_, _ = io.WriteString(w, `{"error":{"message":"input_video_reference is not supported on this endpoint","type":"invalid_request_error","param":"input","code":"unsupported_type"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"error":{"message":"overloaded","type":"server_error"}}`)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/input_tokens") {
		_, _ = io.WriteString(w, `{"object":"response.input_tokens","input_tokens":11}`)
		return
	}
	_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","model":"gpt-5.1","status":"completed","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
}

func (f *fakeOpenAI) responseCalls() []fakeOpenAIResponseCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.responses)
}

func (f *fakeOpenAI) fileIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.files))
	for id := range f.files {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// fakeOpenAIUpstream 断言出站目标是官方域名，再把连接改到假上游。
type fakeOpenAIUpstream struct {
	service.HTTPUpstream
	fake *fakeOpenAI
}

func (u fakeOpenAIUpstream) Do(req *http.Request, _ string, poolID int64, _ int) (*http.Response, error) {
	u.fake.lastPoolID.Store(poolID)
	if req.URL.Scheme != "https" || req.URL.Host != "api.openai.com" {
		return nil, fmt.Errorf("unexpected upstream %s", req.URL)
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme, clone.URL.Host = "http", strings.TrimPrefix(u.fake.URL, "http://")
	clone.Host = ""
	return (&http.Client{}).Do(clone) // 与生产一样，传输错误包装为 *url.Error
}

// ---- 归属表与账号 ----

type memoryOpenAIFileRepo struct {
	mu        sync.Mutex
	rows      []service.OpenAIFile
	createErr error
	getErr    error
	markErr   error
	lookups   int
	leases    map[int64]service.OpenAIFileUploadLeaseRequest
	leaseSeq  int64
}

func (r *memoryOpenAIFileRepo) Create(ctx context.Context, file *service.OpenAIFile, leaseID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := errors.Join(ctx.Err(), r.createErr); err != nil {
		return err
	}
	row := *file
	row.ID = int64(len(r.rows) + 1)
	r.rows = append(r.rows, row)
	delete(r.leases, leaseID)
	return nil
}

func (r *memoryOpenAIFileRepo) ActiveFileAccountIDs(_ context.Context, userID int64, now time.Time) (ids []int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.UserID == userID && row.DeletedAt == nil && (row.ExpiresAt == nil || row.ExpiresAt.After(now)) && !slices.Contains(ids, row.AccountID) {
			ids = append(ids, row.AccountID)
		}
	}
	return ids, nil
}

func (r *memoryOpenAIFileRepo) usage(userID, ownLease int64, now time.Time, ignored []int64) (uploads, files, size int64) {
	for id, lease := range r.leases {
		if lease.UserID == userID && id != ownLease {
			uploads, files, size = uploads+1, files+1, size+lease.Bytes
		}
	}
	for _, row := range r.rows {
		if row.UserID == userID && row.DeletedAt == nil && (row.ExpiresAt == nil || row.ExpiresAt.After(now)) && !slices.Contains(ignored, row.AccountID) {
			files, size = files+1, size+row.Bytes
		}
	}
	return uploads, files, size
}

func (r *memoryOpenAIFileRepo) AcquireUploadLease(_ context.Context, req service.OpenAIFileUploadLeaseRequest) (int64, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	uploads, files, size := r.usage(req.UserID, 0, req.Now, req.IgnoredAccountIDs)
	switch {
	case req.MaxUploads > 0 && uploads >= req.MaxUploads:
		return 0, 0, service.ErrOpenAIFileUserUploads
	case req.MaxFiles > 0 && files >= req.MaxFiles:
		return 0, 0, service.ErrOpenAIFileUserFiles
	case req.MaxBytes > 0 && (size >= req.MaxBytes || req.Bytes > req.MaxBytes-size):
		return 0, 0, service.ErrOpenAIFileUserBytes
	}
	if r.leases == nil {
		r.leases = map[int64]service.OpenAIFileUploadLeaseRequest{}
	}
	r.leaseSeq++
	r.leases[r.leaseSeq] = req
	return r.leaseSeq, max(req.MaxBytes-size, 0), nil
}

func (r *memoryOpenAIFileRepo) ReserveUploadBytes(_ context.Context, leaseID int64, req service.OpenAIFileUploadLeaseRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, _, size := r.usage(req.UserID, leaseID, req.Now, req.IgnoredAccountIDs); req.MaxBytes > 0 && req.Bytes > req.MaxBytes-size {
		return service.ErrOpenAIFileUserBytes
	}
	r.leases[leaseID] = req
	return nil
}

func (r *memoryOpenAIFileRepo) ReleaseUploadLease(_ context.Context, leaseID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.leases, leaseID)
	return nil
}

func (r *memoryOpenAIFileRepo) GetByUpstreamIDs(_ context.Context, ids []string) ([]*service.OpenAIFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookups++
	var out []*service.OpenAIFile
	for _, row := range r.rows {
		if slices.Contains(ids, row.UpstreamFileID) {
			out = append(out, &row)
		}
	}
	return out, r.getErr
}

func (r *memoryOpenAIFileRepo) ListByUser(_ context.Context, q service.OpenAIFileListQuery) ([]*service.OpenAIFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*service.OpenAIFile
	for _, row := range r.rows {
		if row.UserID != q.UserID || row.DeletedAt != nil || (q.Purpose != "" && row.Purpose != q.Purpose) ||
			(row.ExpiresAt != nil && !row.ExpiresAt.After(q.Now)) {
			continue
		}
		if q.After != nil && ((q.Ascending && row.ID <= q.After.ID) || (!q.Ascending && row.ID >= q.After.ID)) {
			continue
		}
		out = append(out, &row)
	}
	if !q.Ascending {
		slices.Reverse(out)
	}
	return out[:min(len(out), q.Limit)], nil
}

func (r *memoryOpenAIFileRepo) LatestActiveAccountID(_ context.Context, userID int64, groupID *int64, now time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range slices.Backward(r.rows) {
		if row.UserID == userID && *row.GroupID == *groupID && row.DeletedAt == nil && (row.ExpiresAt == nil || row.ExpiresAt.After(now)) {
			return row.AccountID, nil
		}
	}
	return 0, nil
}

func (r *memoryOpenAIFileRepo) MarkDeleted(_ context.Context, id int64, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.markErr != nil {
		return r.markErr
	}
	r.rows[id-1].Status, r.rows[id-1].DeletedAt = service.OpenAIFileStatusDeleted, &at
	return nil
}

func (r *memoryOpenAIFileRepo) snapshot() []service.OpenAIFile {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.rows)
}

func (r *memoryOpenAIFileRepo) update(id string, change func(*service.OpenAIFile)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.rows {
		if r.rows[i].UpstreamFileID == id {
			change(&r.rows[i])
		}
	}
}

type openAIFilesAccountRepo struct {
	service.AccountRepository
	accounts []*service.Account
	readErr  *error
}

func (r openAIFilesAccountRepo) getErr(err error) { *r.readErr = err }

func (r openAIFilesAccountRepo) GetByIDs(ctx context.Context, ids []int64) (out []*service.Account, err error) {
	for _, id := range ids {
		account, err := r.GetByID(ctx, id)
		if errors.Is(err, service.ErrAccountNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, nil
}

func (r openAIFilesAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	if *r.readErr != nil {
		return nil, *r.readErr
	}
	for _, account := range r.accounts {
		if account.ID == id {
			clone := *account
			return &clone, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

func (r openAIFilesAccountRepo) list(platform string) ([]service.Account, error) {
	var out []service.Account
	for _, account := range r.accounts {
		if account.Platform == platform && account.IsSchedulable() {
			out = append(out, *account)
		}
	}
	return out, nil
}

func (r openAIFilesAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, platform string) ([]service.Account, error) {
	return r.list(platform)
}

func (r openAIFilesAccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	return r.list(platform)
}

func (r openAIFilesAccountRepo) ListSchedulableUngroupedByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	return r.list(platform)
}

// openAIFilesSchedulerCache 让锁价与选号看到同一份账号快照。
type openAIFilesSchedulerCache struct {
	service.SchedulerCache
	repo openAIFilesAccountRepo
}

func (c openAIFilesSchedulerCache) GetSnapshot(_ context.Context, bucket service.SchedulerBucket) ([]*service.Account, bool, error) {
	accounts, err := c.repo.list(bucket.Platform)
	out := make([]*service.Account, 0, len(accounts))
	for i := range accounts {
		out = append(out, &accounts[i])
	}
	return out, true, err
}

func (c openAIFilesSchedulerCache) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	return c.repo.GetByID(ctx, id)
}

type openAIFilesGatewayCache struct {
	service.GatewayCache
	mu       sync.Mutex
	bindings map[string]int64
}

func (c *openAIFilesGatewayCache) GetSessionAccountID(_ context.Context, _ int64, key string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id, ok := c.bindings[key]; ok {
		return id, nil
	}
	return 0, service.ErrStickySessionNotFound
}

func (c *openAIFilesGatewayCache) SetSessionAccountID(_ context.Context, _ int64, key string, id int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bindings[key] = id
	return nil
}
func (c *openAIFilesGatewayCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}
func (c *openAIFilesGatewayCache) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func filesAccount(id int64, key, baseURL string) *service.Account {
	return &service.Account{
		ID: id, Name: key, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Priority: int(id),
		Credentials: map[string]any{"api_key": key, "base_url": baseURL},
	}
}

// ---- 组装：真实路由 + 真实 handler + 真实 service ----

type openAIFilesFixture struct {
	t        *testing.T
	fake     *fakeOpenAI
	repo     *memoryOpenAIFileRepo
	accounts openAIFilesAccountRepo
	cfg      *config.Config
	gateway  *service.OpenAIGatewayService
	settings *service.SettingService
	stored   *memorySettingRepo
	slots    *service.ConcurrencyService
	server   *httptest.Server
	router   *gin.Engine
	// userConcurrency 是认证结果里的用户并发数，0 表示不限。
	userConcurrency int
}

const openAIFilesGroupID = int64(31)

func newOpenAIFilesFixture(t *testing.T, enabled bool, accounts ...*service.Account) *openAIFilesFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// 从 viper 默认值出发，避免测到生产走不到的零值分支。
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("JWT_SECRET", strings.Repeat("x", 32))
	cfg, err := config.Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.OpenAIFilesEnabled, "默认必须关闭")
	cfg.Gateway.OpenAIFilesEnabled = enabled
	cfg.RunMode = config.RunModeSimple

	f := &openAIFilesFixture{t: t, fake: newFakeOpenAI(t), repo: &memoryOpenAIFileRepo{}, accounts: openAIFilesAccountRepo{accounts: accounts, readErr: new(error)}, cfg: cfg,
		stored: &memorySettingRepo{values: map[string]string{}}}
	f.restart()
	return f
}

// restart 用同一张归属表重建全部服务，模拟进程重启。
func (f *openAIFilesFixture) restart() {
	if f.server != nil {
		f.server.Close()
	}
	slots := f.slots
	if slots == nil {
		slots = service.NewConcurrencyService(nil)
	}
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, f.cfg, nil)
	f.t.Cleanup(billing.Stop)
	f.settings = service.NewSettingService(f.stored, f.cfg)
	f.gateway = service.NewOpenAIGatewayService(f.accounts, nil, nil, nil, nil, nil,
		&openAIFilesGatewayCache{bindings: map[string]int64{}}, f.cfg,
		service.NewSchedulerSnapshotService(openAIFilesSchedulerCache{repo: f.accounts}, nil, nil, nil, f.cfg), f.slots, service.NewBillingService(f.cfg, nil), nil, billing,
		fakeOpenAIUpstream{fake: f.fake}, nil, nil, nil, nil, nil, nil, f.settings, nil)
	f.gateway.SetOpenAIFileRepository(f.repo)
	openAIHandler := handler.NewOpenAIGatewayHandler(f.gateway, slots, billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, f.cfg), nil, nil, nil, nil, f.cfg)

	price, zero := 1e-6, 0.0
	groupID := openAIFilesGroupID
	auth := func(c *gin.Context) {
		users := map[string]int64{"alice": 1, "bob": 2, "alice-claude": 1}
		name := bearer(c.Request)
		userID, ok := users[name]
		if !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		platform := service.PlatformOpenAI
		if name == "alice-claude" {
			platform = service.PlatformAnthropic
		}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
			ID: userID + 100, UserID: userID, GroupID: &groupID, User: &service.User{ID: userID},
			Group: &service.Group{ID: groupID, Platform: platform, ModelPricing: []service.ChannelModelPricing{{
				Models: []string{"gpt-5.1"}, InputPrice: &price, OutputPrice: &price, CacheReadPrice: &zero, CacheWritePrice: &zero}}},
		})
		c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: userID, Concurrency: f.userConcurrency})
		c.Next()
	}
	generic := handler.NewGatewayHandler(nil, f.gateway, nil, nil, nil, service.NewConcurrencyService(nil), billing, nil, nil, nil, nil, nil, nil, f.cfg, nil)
	router := gin.New()
	RegisterGatewayRoutes(router, &handler.Handlers{Gateway: generic, OpenAIGateway: openAIHandler, AsyncImage: handler.NewAsyncImageHandler(nil, nil)},
		servermiddleware.APIKeyAuthMiddleware(auth), nil, nil, nil, nil, nil, f.cfg)
	f.router = router
	f.server = httptest.NewServer(router)
	f.t.Cleanup(f.server.Close)
}

func (f *openAIFilesFixture) do(user, method, path, contentType string, body io.Reader) (int, http.Header, string) {
	f.t.Helper()
	req, err := http.NewRequest(method, f.server.URL+path, body)
	require.NoError(f.t, err)
	req.Header.Set("Authorization", "Bearer "+user)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(f.t, err)
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	require.NoError(f.t, err)
	return resp.StatusCode, resp.Header, string(payload)
}

type formField struct{ name, value string }

// uploadForm 按给定顺序编码字段；"file" 字段编码为文件。
func uploadForm(fields ...formField) (string, *bytes.Buffer) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, field := range fields {
		if field.name == "file" {
			part, _ := w.CreatePart(textproto.MIMEHeader{
				"Content-Disposition": {`form-data; name="file"; filename="clip.mp4"`}, "Content-Type": {"video/mp4"}})
			_, _ = io.WriteString(part, field.value)
			continue
		}
		_ = w.WriteField(field.name, field.value)
	}
	_ = w.Close()
	return w.FormDataContentType(), &buf
}

func (f *openAIFilesFixture) mustUpload(user, content string) string {
	f.t.Helper()
	contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", content})
	status, _, payload := f.do(user, http.MethodPost, "/v1/files", contentType, body)
	require.Equal(f.t, http.StatusOK, status, payload)
	id := gjson.Get(payload, "id").String()
	require.NotEmpty(f.t, id)
	return id
}

func (f *openAIFilesFixture) respond(user, input string) (int, string) {
	status, _, payload := f.do(user, http.MethodPost, "/v1/responses", "application/json", strings.NewReader(`{"model":"gpt-5.1","stream":false,"input":`+input+`}`))
	return status, payload
}

func fileInput(ids ...string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf(`{"type":"input_file","file_id":%q}`, id))
	}
	return `[{"type":"message","role":"user","content":[` + strings.Join(parts, ",") + `]}]`
}

func requireOpenAIErrorShape(t *testing.T, payload string) {
	t.Helper()
	for _, key := range []string{"message", "type", "param", "code"} {
		require.True(t, gjson.Get(payload, "error."+key).Exists(), "缺少 error.%s：%s", key, payload)
	}
}

const officialBase = "https://api.openai.com/v1"

// ---- 用例 ----

func TestOpenAIFilesGateOffRegistersNothing(t *testing.T) {
	f := newOpenAIFilesFixture(t, false, filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase))
	contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", "x"})
	for _, path := range []string{"/v1/files", "/files"} {
		status, _, payload := f.do("alice", http.MethodPost, path, contentType, bytes.NewReader(body.Bytes()))
		require.Equal(t, http.StatusNotFound, status)
		require.Equal(t, "404 page not found", payload, "必须是未注册路由的原始应答")
	}
	require.Zero(t, f.fake.uploads)

	// 关闭时仍检查已登记文件的归属：他人的记录返回 404，不转发、不查上游。
	f.repo.rows = []service.OpenAIFile{{ID: 1, UserID: 2, AccountID: 2, UpstreamFileID: "file-x"}}
	status, payload := f.respond("alice", fileInput("file-x"))
	require.Equal(t, http.StatusNotFound, status, payload)
	require.Equal(t, "No such File object: file-x", gjson.Get(payload, "error.message").String())
	require.Empty(t, f.fake.responseCalls())
	require.Greater(t, f.repo.lookups, 0)
	// 其他入口同样拒绝已登记的外人文件。
	status, _, payload = f.do("alice", http.MethodPost, "/v1/chat/completions", "application/json", strings.NewReader(chatFileBody("file-x")))
	require.Equal(t, http.StatusNotFound, status, payload)
	require.Empty(t, f.fake.responseCalls())
	// WebSocket 与非 OpenAI 平台的 /responses 直接调用这项检查，不经过按开关挂载的中间件。
	var fileErr *service.OpenAIFileError
	err := f.gateway.RejectOpenAIFileReferences(context.Background(), 1, "", []byte(chatFileBody("file-x")), "unsupported")
	require.ErrorAs(t, err, &fileErr)
	require.Equal(t, http.StatusNotFound, fileErr.Status)
	// 未登记的 id 在开关关闭但可读时仍按旧行为转发。
	status, payload = f.respond("alice", fileInput("file-unknown"))
	require.Equal(t, http.StatusOK, status, payload)
	require.Len(t, f.fake.responseCalls(), 1)
}

func chatFileBody(id string) string {
	return `{"model":"gpt-5.1","messages":[{"role":"user","content":[{"type":"text","text":"summarize the quarterly report"},{"type":"file","file":{"file_id":"` + id + `"}}]}]}`
}

// 从路由表枚举入口，而不是手写清单：以后新增的入口若没挂检查，这里会失败。
func TestOpenAIFilesOtherEntriesRejectKnownFiles(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	id := f.mustUpload("alice", "secret")
	exempt := func(path string) bool {
		switch path {
		case "/v1/responses", "/responses", "/backend-api/codex/responses", // 校验并固定账号
			"/v1/files", "/files", "/v1/files/", "/files/": // Files API 本身
			return true
		}
		// Gemini 协议没有 file_id 字段，转换后也不会产生；antigravity 只用 antigravity 账号。
		return strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/antigravity/")
	}
	bodies := map[string]string{
		"/v1/messages":           `{"model":"gpt-5.1","max_tokens":9,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"` + id + `"}}]}]}`,
		"/v1/images/edits":       `{"model":"gpt-image-2","prompt":"p","images":[{"file_id":"` + id + `"}]}`,
		"/v1/images/generations": `{"model":"gpt-image-2","prompt":"p","mask":{"file_id":"` + id + `"}}`,
		"/v1/embeddings":         `{"model":"gpt-5.1","input":[{"type":"input_file","\u0066ile_id":"` + id + `"}]}`,
	}
	checked := map[string]bool{}
	for _, route := range f.router.Routes() {
		if (route.Method != http.MethodPost && route.Method != http.MethodPatch) || exempt(route.Path) {
			continue
		}
		checked[route.Path] = true
		body := bodies[route.Path]
		if body == "" {
			body = chatFileBody(id)
		}
		path := strings.NewReplacer("*subpath", "other", ":voice_id", "v1", ":id", "b1").Replace(route.Path)
		t.Run(route.Method+route.Path, func(t *testing.T) {
			status, _, payload := f.do("bob", route.Method, path, "application/json", strings.NewReader(body))
			require.Equal(t, http.StatusNotFound, status, payload)
			require.Equal(t, "No such File object: "+id, gjson.Get(payload, "error.message").String())
			require.Equal(t, "id", gjson.Get(payload, "error.param").String())
			requireOpenAIErrorShape(t, payload)
			require.Equal(t, strings.Contains(path, "/messages"), gjson.Get(payload, "type").String() == "error")

			status, _, payload = f.do("alice", route.Method, path, "application/json", strings.NewReader(body))
			require.Equal(t, http.StatusBadRequest, status, payload)
			require.Equal(t, "file_reference_unsupported", gjson.Get(payload, "error.code").String())
			require.Contains(t, gjson.Get(payload, "error.message").String(), "/v1/responses")
		})
	}
	for _, path := range []string{"/v1/chat/completions", "/chat/completions", "/v1/messages", "/v1/messages/count_tokens", "/v1/images/edits", "/images/generations",
		"/v1/images/edits/async", "/v1/images/batches", "/v1/embeddings", "/v1/responses/*subpath", "/backend-api/codex/responses/*subpath", "/v1/alpha/search"} {
		require.True(t, checked[path], path)
	}

	// multipart 图片编辑会把未知字段原样转发给上游。
	for _, field := range []formField{{"mask[file_id]", id}, {"images", `[{"file_id":"` + id + `"}]`}} {
		for user, want := range map[string]int{"bob": 404, "alice": 400} {
			contentType, form := uploadForm(formField{"model", "gpt-image-2"}, formField{"prompt", "p"}, formField{"file", "x"}, field)
			status, _, payload := f.do(user, http.MethodPost, "/v1/images/edits", contentType, form)
			require.Equal(t, want, status, payload)
			require.Contains(t, []string{"No such File object: " + id, "Uploaded files are only supported on POST /v1/responses"}, gjson.Get(payload, "error.message").String())
		}
	}
	require.Empty(t, f.fake.responseCalls())

	// 没有 file_id 时不查表；未登记的 id 保持原行为，照常到达上游。
	f.repo.lookups = 0
	_, _, _ = f.do("alice", http.MethodPost, "/v1/chat/completions", "application/json", strings.NewReader(`{"model":"gpt-5.1","messages":[{"role":"user","content":"summarize the quarterly report"}]}`))
	require.Zero(t, f.repo.lookups)
	require.NotEmpty(t, f.fake.responseCalls())
	before := len(f.fake.responseCalls())
	_, _, _ = f.do("alice", http.MethodPost, "/v1/chat/completions", "application/json", strings.NewReader(chatFileBody("file-unknown")))
	require.Greater(t, len(f.fake.responseCalls()), before)
}

// compact 与 input_tokens 是通配子路径里仅有的例外：规则与 /responses 相同，固定到文件所在账号。
func TestOpenAIFilesPinnedResponsesSubpaths(t *testing.T) {
	for _, prefix := range []string{"/v1/responses", "/responses", "/backend-api/codex/responses"} {
		for _, subpath := range []string{"/compact", "/input_tokens"} {
			t.Run(prefix+subpath, func(t *testing.T) {
				k1, k2 := filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase)
				f := newOpenAIFilesFixture(t, true, k1, k2)
				k2.Schedulable = false
				onFirst := f.mustUpload("alice", "1")
				k1.Schedulable, k2.Schedulable = false, true
				onSecond := f.mustUpload("alice", "2")
				k1.Schedulable = true
				post := func(user string, ids ...string) (int, string) {
					status, _, payload := f.do(user, http.MethodPost, prefix+subpath, "application/json", strings.NewReader(`{"model":"gpt-5.1","input":`+fileInput(ids...)+`}`))
					return status, payload
				}
				calls := func() (keys []string) {
					for _, call := range f.fake.responseCalls() {
						keys = append(keys, call.key)
						require.Contains(t, call.body, onSecond)
					}
					f.fake.mu.Lock()
					defer f.fake.mu.Unlock()
					f.fake.responses = nil
					return keys
				}

				status, payload := post("alice", onSecond)
				require.Equal(t, http.StatusOK, status, payload)
				require.Equal(t, []string{"k2"}, calls())

				// 上游拒绝该类型：原样告知，不换号，也不退回本地估算。
				f.fake.responseStatus["k2"] = http.StatusBadRequest
				status, payload = post("alice", onSecond)
				require.Equal(t, http.StatusBadRequest, status, payload)
				require.Contains(t, gjson.Get(payload, "error.message").String(), "input_video_reference is not supported")
				require.Equal(t, []string{"k2"}, calls())
				f.fake.responseStatus["k2"] = http.StatusInternalServerError
				status, payload = post("alice", onSecond)
				require.GreaterOrEqual(t, status, 500, payload)
				require.Equal(t, []string{"k2"}, slices.Compact(calls()), "不得换号")
				f.fake.responseStatus = map[string]int{}
				f.restart()

				reject := func(user string, want int, field, value string, ids ...string) {
					t.Helper()
					status, payload := post(user, ids...)
					require.Equal(t, want, status, payload)
					require.Equal(t, value, gjson.Get(payload, "error."+field).String())
					require.Empty(t, calls())
				}
				reject("bob", http.StatusNotFound, "message", "No such File object: "+onSecond, onSecond)
				reject("alice", http.StatusBadRequest, "code", "file_account_conflict", onFirst, onSecond)
				k2.Schedulable = false
				reject("alice", http.StatusServiceUnavailable, "code", "file_account_unavailable", onSecond)
				past := time.Now().Add(-time.Second)
				f.repo.update(onSecond, func(file *service.OpenAIFile) { file.ExpiresAt = &past })
				reject("alice", http.StatusBadRequest, "code", "file_expired", onSecond)
				f.repo.update(onSecond, func(file *service.OpenAIFile) { file.DeletedAt = &past })
				reject("alice", http.StatusBadRequest, "code", "file_deleted", onSecond)
			})
		}
	}
}

func TestOpenAIFilesDisabledStillChecksRegisteredFileReferences(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	id := f.mustUpload("alice", "private file")
	f.set(`{"enabled":false}`)

	status, _, payload := f.do("bob", http.MethodPost, "/v1/responses", "application/json", strings.NewReader(`{"model":"gpt-5.1","input":`+fileInput(id)+`}`))
	require.Equal(t, http.StatusNotFound, status, payload)
	require.Equal(t, "No such File object: "+id, gjson.Get(payload, "error.message").String())
	require.Empty(t, f.fake.responseCalls(), "foreign registered file must not reach upstream")

	status, payload = f.respond("alice", fileInput(id))
	require.Equal(t, http.StatusBadRequest, status, payload)
	require.Equal(t, "openai_files_disabled", gjson.Get(payload, "error.code").String())
	require.Empty(t, f.fake.responseCalls(), "owned registered file must not reach upstream while disabled")

	status, payload = f.respond("alice", fileInput("file-unknown"))
	require.Equal(t, http.StatusOK, status, payload)
	require.Len(t, f.fake.responseCalls(), 1, "unknown IDs retain legacy forwarding when setting is readable and disabled")
}

func TestOpenAIFilesUploadPrefersAccountOfLatestFile(t *testing.T) {
	k1, k2 := filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase)
	f := newOpenAIFilesFixture(t, true, k1, k2)
	upload := func(user string) (string, int64) {
		id := f.mustUpload(user, "x")
		rows := f.repo.snapshot()
		return id, rows[len(rows)-1].AccountID
	}
	k1.Schedulable = false
	first, account := upload("alice")
	require.Equal(t, int64(2), account)
	k1.Schedulable = true

	_, account = upload("bob")
	require.Equal(t, int64(1), account, "没有历史文件的用户按常规选号")
	second, account := upload("alice")
	require.Equal(t, int64(2), account, "沿用最近文件所在的账号")

	k2.Schedulable = false
	third, account := upload("alice")
	require.Equal(t, int64(1), account, "不可调度时回到常规选号")
	k2.Schedulable = true
	now := time.Now()
	f.repo.update(third, func(file *service.OpenAIFile) { file.DeletedAt = &now })
	k2.Credentials["base_url"] = "https://relay.example.com"
	fourth, account := upload("alice")
	require.Equal(t, int64(1), account, "不再指向官方域名时回到常规选号")
	k2.Credentials["base_url"] = officialBase

	f.repo.update(fourth, func(file *service.OpenAIFile) { file.ExpiresAt = &now })
	fifth, account := upload("alice")
	require.Equal(t, int64(2), account, "已删除与已过期的文件不参与")
	otherGroup := openAIFilesGroupID + 1
	for _, id := range []string{first, second, fifth} {
		f.repo.update(id, func(file *service.OpenAIFile) { file.GroupID = &otherGroup })
	}
	_, account = upload("alice")
	require.Equal(t, int64(1), account, "其他分组的文件不参与")
}

func TestOpenAIFilesUploadRecordsMetadata(t *testing.T) {
	for _, order := range []string{"purpose first", "file first"} {
		t.Run(order, func(t *testing.T) {
			f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
			fields := []formField{{"purpose", "user_data"}, {"expires_after[anchor]", "created_at"}, {"expires_after[seconds]", "3600"}, {"file", "hello"}}
			if order == "file first" {
				slices.Reverse(fields)
			}
			contentType, body := uploadForm(fields...)
			status, _, payload := f.do("alice", http.MethodPost, "/files", contentType, body)
			require.Equal(t, http.StatusOK, status, payload)
			require.Equal(t, "file", gjson.Get(payload, "object").String())

			rows := f.repo.snapshot()
			require.Len(t, rows, 1)
			digest := sha256.Sum256([]byte("hello"))
			row := rows[0]
			require.Equal(t, gjson.Get(payload, "id").String(), row.UpstreamFileID, "客户端拿到的就是上游 id")
			require.Equal(t, []any{int64(1), int64(101), openAIFilesGroupID, int64(1), "clip.mp4", "video/mp4", int64(5), "user_data", hex.EncodeToString(digest[:]), "processed"},
				[]any{row.UserID, row.APIKeyID, *row.GroupID, row.AccountID, row.Filename, row.MIME, row.Bytes, row.Purpose, row.SHA256, row.Status})
			stored := f.fake.files[row.UpstreamFileID]
			require.Equal(t, row.SHA256, stored.sha256)
			require.Contains(t, stored.expiresAfter, "expires_after[anchor]=created_at;")
			require.Contains(t, stored.expiresAfter, "expires_after[seconds]=3600;")
		})
	}
}

// 上游在客户端发完之前就收到数据，且整个上传的内存占用远小于文件大小；
// 文件同时大于 max_body_size，证明上传不受读体中间件约束。
func TestOpenAIFilesUploadStreamsWithoutBuffering(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	const size = 96 << 20
	f.cfg.Gateway.MaxBodySize = 1 << 20
	f.cfg.Gateway.RequestBodyMemoryBudgetBytes = 1 << 20
	f.restart()

	firstBytes := make(chan struct{})
	var once sync.Once
	var peak uint64
	f.fake.onUploadBytes = func(total int64) {
		once.Do(func() { close(firstBytes) })
		if total%(16<<20) < 64<<10 {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapAlloc)
		}
	}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	digest := sha256.New()
	go func() {
		_ = form.WriteField("purpose", "user_data")
		part, _ := form.CreateFormFile("file", "big.bin")
		chunk := bytes.Repeat([]byte("0123456789abcdef"), 64<<10)
		out := io.MultiWriter(part, digest)
		_, _ = out.Write(chunk)
		select {
		case <-firstBytes:
		case <-time.After(10 * time.Second):
			_ = writer.CloseWithError(errors.New("上游在客户端发完之前没有收到任何数据"))
			return
		}
		for sent := len(chunk); sent < size; sent += len(chunk) {
			_, _ = out.Write(chunk)
		}
		_ = form.Close()
		_ = writer.Close()
	}()
	status, _, payload := f.do("alice", http.MethodPost, "/v1/files", form.FormDataContentType(), reader)
	require.Equal(t, http.StatusOK, status, payload)
	rows := f.repo.snapshot()
	require.Equal(t, int64(size), rows[0].Bytes)
	require.Equal(t, hex.EncodeToString(digest.Sum(nil)), rows[0].SHA256)
	require.Less(t, int64(peak)-int64(before.HeapAlloc), int64(size/3), "堆增长不得接近文件大小")
}

func TestOpenAIFilesUploadRejectsInvalidForms(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	for name, tc := range map[string]struct {
		fields []formField
		param  string
	}{
		"purpose before file": {[]formField{{"purpose", "assistants"}, {"file", "x"}}, "purpose"},
		"purpose after file":  {[]formField{{"file", "x"}, {"purpose", "batch"}}, "purpose"},
		"missing purpose":     {[]formField{{"file", "x"}}, "purpose"},
		"missing file":        {[]formField{{"purpose", "user_data"}}, "file"},
		"duplicate purpose":   {[]formField{{"purpose", "user_data"}, {"purpose", "user_data"}, {"file", "x"}}, "purpose"},
		"unknown field":       {[]formField{{"purpose", "user_data"}, {"model", "x"}, {"file", "x"}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			contentType, body := uploadForm(tc.fields...)
			status, _, payload := f.do("alice", http.MethodPost, "/v1/files", contentType, body)
			require.Equal(t, http.StatusBadRequest, status, payload)
			require.Equal(t, tc.param, gjson.Get(payload, "error.param").String(), payload)
			requireOpenAIErrorShape(t, payload)
		})
	}
	status, _, payload := f.do("alice", http.MethodPost, "/v1/files", "application/json", strings.NewReader(`{}`))
	require.Equal(t, http.StatusBadRequest, status, payload)
	require.Empty(t, f.fake.fileIDs(), "校验失败不得在上游留下文件")
	require.Empty(t, f.repo.snapshot())
}

func TestOpenAIFilesUploadRejectsOversizeByContentLength(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/v1/files", http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer alice")
	req.Body, req.ContentLength = io.NopCloser(strings.NewReader("")), 600<<20
	req.Header.Set("Expect", "100-continue")
	resp, err := (&http.Client{Transport: &http.Transport{ExpectContinueTimeout: 10 * time.Second}}).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	require.Zero(t, f.fake.uploads)
}

func TestOpenAIFilesUploadAccountEligibility(t *testing.T) {
	oauth := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{"access_token": "t"}}
	thirdParty := filesAccount(2, "relay", "https://relay.example.com/v1")
	lookalike := filesAccount(3, "lookalike", "https://api.openai.com.evil.example/v1")

	f := newOpenAIFilesFixture(t, true, oauth, thirdParty, lookalike)
	contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", "x"})
	status, _, payload := f.do("alice", http.MethodPost, "/v1/files", contentType, bytes.NewReader(body.Bytes()))
	require.Equal(t, http.StatusServiceUnavailable, status, payload)
	require.Contains(t, gjson.Get(payload, "error.message").String(), "api.openai.com")
	require.Zero(t, f.fake.uploads)

	// 默认 base_url（留空）等同官方；优先级更高的不合格账号不参与。
	f = newOpenAIFilesFixture(t, true, oauth, thirdParty, lookalike, filesAccount(9, "k9", ""))
	f.mustUpload("alice", "x")
	require.Equal(t, int64(9), f.repo.snapshot()[0].AccountID)
}

func TestOpenAIFilesUploadUpstreamRefusalIsPassedOnWithoutRetry(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase))
	for upstream, want := range map[int]int{400: 400, 429: 429, 500: 500, 401: 502} {
		f.fake.configure(func() { f.fake.uploadStatus, f.fake.uploads = upstream, 0 })
		// 上游不读完大请求体就应答，网关不得卡住。
		contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", strings.Repeat("x", 4<<20)})
		status, header, payload := f.do("alice", http.MethodPost, "/v1/files", contentType, body)
		require.Equal(t, want, status, payload)
		require.Equal(t, 1, f.fake.uploads, "不得换账号重试")
		if upstream == 429 {
			require.Equal(t, "7", header.Get("Retry-After"))
		}
		if upstream == 401 {
			require.NotContains(t, payload, "storage quota")
		} else {
			require.Equal(t, "storage quota exceeded", gjson.Get(payload, "error.message").String())
		}
	}
	require.Empty(t, f.repo.snapshot())
}

func TestOpenAIFilesStoreFailureRemovesUpstreamFile(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	f.repo.createErr = errors.New("db down")
	contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", "x"})
	status, _, payload := f.do("alice", http.MethodPost, "/v1/files", contentType, body)
	require.Equal(t, http.StatusInternalServerError, status, payload)
	require.NotContains(t, payload, "db down")
	require.Empty(t, f.fake.fileIDs(), "未登记的上游文件必须删除")
	require.Len(t, f.fake.deletes, 1)
}

// 上游已读完请求体、尚未应答时客户端断开：文件必须仍被登记。
func TestOpenAIFilesClientDisconnectAfterUploadStillRecords(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	ctx, cancel := context.WithCancel(context.Background())
	f.fake.beforeAccept = func() {
		cancel()
		time.Sleep(200 * time.Millisecond) // 让网关先观察到断开
	}
	contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", "x"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.server.URL+"/v1/files", body)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer alice")
	req.Header.Set("Content-Type", contentType)
	_, err = http.DefaultClient.Do(req)
	require.Error(t, err)
	require.Eventually(t, func() bool { return len(f.repo.snapshot()) == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, f.fake.fileIDs(), []string{f.repo.snapshot()[0].UpstreamFileID})
}

// 请求体中途断开：上游收到的是不完整请求，不得产生文件或记录。
func TestOpenAIFilesClientDisconnectMidUploadLeavesNothing(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	started := make(chan struct{})
	var once sync.Once
	f.fake.onUploadBytes = func(int64) { once.Do(func() { close(started) }) }
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	go func() {
		_ = form.WriteField("purpose", "user_data")
		part, _ := form.CreateFormFile("file", "a.bin")
		_, _ = part.Write(bytes.Repeat([]byte("x"), 256<<10))
		<-started
		_ = writer.CloseWithError(errors.New("client died"))
	}()
	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/v1/files", reader)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer alice")
	req.Header.Set("Content-Type", form.FormDataContentType())
	_, err = http.DefaultClient.Do(req)
	require.Error(t, err)
	f.server.Close() // 等待 handler 结束
	require.Empty(t, f.fake.fileIDs())
	require.Empty(t, f.repo.snapshot())
}

func TestOpenAIFilesTenantIsolation(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secret") }
	id := f.mustUpload("alice", "secret")

	for _, prefix := range []string{"/v1", ""} {
		for _, tc := range []struct{ method, suffix string }{{"GET", ""}, {"GET", "/content"}, {"DELETE", ""}} {
			foreignStatus, _, foreign := f.do("bob", tc.method, prefix+"/files/"+id+tc.suffix, "", nil)
			missingStatus, _, missing := f.do("bob", tc.method, prefix+"/files/file-missing"+tc.suffix, "", nil)
			require.Equal(t, http.StatusNotFound, foreignStatus)
			require.Equal(t, missingStatus, foreignStatus)
			require.Equal(t, strings.ReplaceAll(missing, "file-missing", id), foreign, "别人的文件必须与不存在无法区分")
			requireOpenAIErrorShape(t, foreign)
		}
	}
	require.Empty(t, f.fake.deletes)

	_, _, list := f.do("bob", http.MethodGet, "/v1/files", "", nil)
	require.JSONEq(t, `{"object":"list","data":[],"first_id":"","last_id":"","has_more":false}`, list)
	status, _, _ := f.do("bob", http.MethodGet, "/v1/files?after="+id, "", nil)
	require.Equal(t, http.StatusNotFound, status, "游标不得泄漏别人的文件")

	// 已删除的文件对别人同样只是 404，不能暴露状态。
	f.repo.update(id, func(file *service.OpenAIFile) { now := time.Now(); file.DeletedAt = &now })
	for _, input := range []string{fileInput(id),
		`[{"type":"message","role":"user","content":[{"type":"input_image","file_id":"` + id + `"}]}]`,
		`[{"type":"message","role":"user","content":[{"type":"input_audio","file_id":"` + id + `"}]}]`,
		`[{"type":"message","role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"` + id + `"}]}]`,
		`[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":[{"type":"input_file","file_id":"` + id + `"}]}]`,
		`[{"type":"message","role":"user","content":"summarize the quarterly report"},{"type":"video_read_call","id":"v","call_id":"c","execution":"server","file_id":"` + id + `"}]`,
		`[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-mine","\u0066ile_id":"` + id + `"}]}]`,
	} {
		status, payload := f.respond("bob", input)
		if status != http.StatusNotFound {
			// 重复键在进入 handler 之前就被字段歧义检查拒绝，同样不会到达上游。
			require.Equal(t, http.StatusBadRequest, status, payload)
			require.Contains(t, payload, "more than once")
			continue
		}
		requireOpenAIErrorShape(t, payload)
	}
	status, _, _ = f.do("bob", http.MethodPost, "/v1/responses", "application/json", strings.NewReader(
		`{"model":"gpt-5.1","input":"summarize the quarterly report","tools":[{"type":"code_interpreter","container":{"type":"auto","file_ids":["`+id+`"]}}]}`))
	require.Equal(t, http.StatusNotFound, status)
	// 变量名与被跳过的键同名时也不得漏检。
	for _, name := range []string{"doc", "metadata", "results"} {
		status, _, _ = f.do("bob", http.MethodPost, "/v1/responses", "application/json", strings.NewReader(
			`{"model":"gpt-5.1","input":"summarize the quarterly report","prompt":{"id":"pmpt_1","variables":{"`+name+`":{"type":"input_file","file_id":"`+id+`"}}}}`))
		require.Equal(t, http.StatusNotFound, status, name)
	}
	status, _, _ = f.do("bob", http.MethodPost, "/v1/responses/input_tokens", "application/json", strings.NewReader(`{"model":"gpt-5.1","input":`+fileInput(id)+`}`))
	require.Equal(t, http.StatusNotFound, status)
	require.Empty(t, f.fake.responseCalls())
}

func TestOpenAIFilesList(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	first, second, third := f.mustUpload("alice", "1"), f.mustUpload("alice", "2"), f.mustUpload("alice", "3")
	f.mustUpload("bob", "b")
	list := func(query string) (ids []string, payload string) {
		status, _, payload := f.do("alice", http.MethodGet, "/v1/files"+query, "", nil)
		require.Equal(t, http.StatusOK, status, payload)
		for _, item := range gjson.Get(payload, "data.#.id").Array() {
			ids = append(ids, item.String())
		}
		return ids, payload
	}
	ids, payload := list("")
	require.Equal(t, []string{third, second, first}, ids)
	require.Equal(t, "file", gjson.Get(payload, "data.0.object").String())
	require.Equal(t, int64(1), gjson.Get(payload, "data.0.bytes").Int())
	ids, payload = list("?limit=2&order=asc")
	require.Equal(t, []string{first, second}, ids)
	require.True(t, gjson.Get(payload, "has_more").Bool())
	require.Equal(t, second, gjson.Get(payload, "last_id").String())
	ids, payload = list("?limit=2&order=asc&after=" + second)
	require.Equal(t, []string{third}, ids)
	require.False(t, gjson.Get(payload, "has_more").Bool())
	ids, _ = list("?purpose=batch")
	require.Empty(t, ids)
	past := time.Now().Add(-time.Minute)
	f.repo.update(first, func(file *service.OpenAIFile) { file.ExpiresAt = &past })
	ids, _ = list("")
	require.Equal(t, []string{third, second}, ids)
	for _, query := range []string{"?limit=0", "?limit=10001", "?limit=x", "?order=up"} {
		status, _, payload := f.do("alice", http.MethodGet, "/v1/files"+query, "", nil)
		require.Equal(t, http.StatusBadRequest, status, payload)
	}
}

func TestOpenAIFilesRetrieveAndContentUseOwningAccount(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase))
	id := f.mustUpload("alice", "x")
	f.accounts.accounts[0].Schedulable = false // 不可调度的账号仍要能读取自己名下的文件
	status, _, payload := f.do("alice", http.MethodGet, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusOK, status, payload)
	require.Equal(t, "upstream", gjson.Get(payload, "from").String())

	release := make(chan struct{})
	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Disposition", `attachment; filename="clip.mp4"`)
		w.Header().Set("Content-Length", fmt.Sprint(1<<20+4))
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "tail")
	}
	req, _ := http.NewRequest(http.MethodGet, f.server.URL+"/v1/files/"+id+"/content", nil)
	req.Header.Set("Authorization", "Bearer alice")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_, err = io.ReadFull(resp.Body, make([]byte, 64<<10))
	require.NoError(t, err, "上游未发完时客户端就应收到内容")
	close(release)
	rest, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.True(t, bytes.HasSuffix(rest, []byte("tail")))
	require.Equal(t, "video/mp4", resp.Header.Get("Content-Type"))
	require.Contains(t, resp.Header.Get("Content-Disposition"), "clip.mp4")

	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"Not allowed to download files of purpose: user_data","type":"invalid_request_error","param":null,"code":null}}`)
	}
	status, _, payload = f.do("alice", http.MethodGet, "/v1/files/"+id+"/content", "", nil)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "Not allowed to download files of purpose: user_data", gjson.Get(payload, "error.message").String())

	// 长度未知的内容中途断流：客户端必须看到错误，而不是一个「完整」的短文件。
	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 64<<10))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	req, _ = http.NewRequest(http.MethodGet, f.server.URL+"/v1/files/"+id+"/content", nil)
	req.Header.Set("Authorization", "Bearer alice")
	resp, err = http.DefaultClient.Do(req)
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	require.Error(t, err)

	// 账号改指第三方后，文件与密钥都不得发过去。
	f.accounts.accounts[0].Credentials = map[string]any{"api_key": "k1", "base_url": "https://relay.example.com"}
	status, _, payload = f.do("alice", http.MethodGet, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusServiceUnavailable, status, payload)
}

func TestOpenAIFilesDelete(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	id := f.mustUpload("alice", "x")
	remove := func() (int, string) {
		status, _, payload := f.do("alice", http.MethodDelete, "/v1/files/"+id, "", nil)
		return status, payload
	}
	f.fake.deleteStatus = 500
	status, payload := remove()
	require.Equal(t, 500, status, payload)
	require.Nil(t, f.repo.snapshot()[0].DeletedAt, "上游失败不得标记删除")

	f.fake.deleteStatus = 0
	f.repo.markErr = errors.New("db down")
	status, _ = remove()
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Empty(t, f.fake.fileIDs())

	// 上游已删、本地未标记：重试遇到上游 404，补上标记并成功。
	f.repo.markErr = nil
	want := fmt.Sprintf(`{"id":%q,"object":"file","deleted":true}`, id)
	status, payload = remove()
	require.Equal(t, http.StatusOK, status, payload)
	require.JSONEq(t, want, payload)
	require.Equal(t, service.OpenAIFileStatusDeleted, f.repo.snapshot()[0].Status, "行保留")

	calls := len(f.fake.deletes)
	status, payload = remove()
	require.Equal(t, http.StatusOK, status)
	require.JSONEq(t, want, payload)
	require.Len(t, f.fake.deletes, calls, "重复删除不再请求上游")
	status, _, _ = f.do("alice", http.MethodGet, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusNotFound, status)
}

func TestOpenAIFilesResponsesPinning(t *testing.T) {
	k1, k2 := filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase)
	f := newOpenAIFilesFixture(t, true, k1, k2)
	onFirst := f.mustUpload("alice", "1")
	k1.Schedulable = false
	onSecond := f.mustUpload("alice", "2")
	k1.Schedulable = true
	require.Equal(t, []int64{1, 2}, []int64{f.repo.snapshot()[0].AccountID, f.repo.snapshot()[1].AccountID})

	reset := func() { f.fake.mu.Lock(); f.fake.responses = nil; f.fake.mu.Unlock() }
	keys := func() (out []string) {
		for _, call := range f.fake.responseCalls() {
			out = append(out, call.key)
		}
		return out
	}

	// 默认调度会选 k1；引用 k2 上的文件必须去 k2，重启后仍然如此。
	for range 2 {
		status, payload := f.respond("alice", fileInput(onSecond))
		require.Equal(t, http.StatusOK, status, payload)
		require.Equal(t, []string{"k2"}, keys())
		require.JSONEq(t, fileInput(onSecond), gjson.Get(f.fake.responseCalls()[0].body, "input").Raw)
		reset()
		f.restart()
	}
	status, _, payload := f.do("alice", http.MethodPost, "/v1/responses/input_tokens", "application/json", strings.NewReader(`{"model":"gpt-5.1","input":`+fileInput(onSecond)+`}`))
	require.Equal(t, http.StatusOK, status, payload)
	require.Equal(t, []string{"k2"}, keys())
	reset()

	// 固定账号失败：不换号。同样的故障在未引用文件时会换号，证明这里确实有号可换。
	f.fake.responseStatus["k2"] = 500
	status, payload = f.respond("alice", fileInput(onSecond))
	require.GreaterOrEqual(t, status, 500, payload)
	require.Equal(t, []string{"k2"}, slices.Compact(keys()))
	require.NotContains(t, payload, "file_account_unavailable", "应返回上游失败，而不是误报账号不可用")
	reset()
	f.restart()
	f.fake.responseStatus = map[string]int{"k1": 500}
	status, payload = f.respond("alice", `"summarize the quarterly report"`)
	require.Equal(t, http.StatusOK, status, payload)
	require.Equal(t, []string{"k1", "k2"}, slices.Compact(keys()))
	reset()
	f.restart()
	f.fake.responseStatus = map[string]int{}

	status, payload = f.respond("alice", fileInput(onFirst, onSecond))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "file_account_conflict", gjson.Get(payload, "error.code").String())

	k2.Schedulable = false
	status, payload = f.respond("alice", fileInput(onSecond))
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Equal(t, "file_account_unavailable", gjson.Get(payload, "error.code").String(), payload)
	k2.Schedulable = true

	// Key 的分组由其他平台服务：明确拒绝，不转发。
	status, _, payload = f.do("alice-claude", http.MethodPost, "/v1/responses", "application/json", strings.NewReader(`{"model":"gpt-5.1","input":`+fileInput(onFirst)+`}`))
	require.Equal(t, http.StatusBadRequest, status, payload)
	require.Equal(t, "file_reference_unsupported", gjson.Get(payload, "error.code").String())

	past := time.Now().Add(-time.Second)
	f.repo.update(onFirst, func(file *service.OpenAIFile) { file.ExpiresAt = &past })
	status, payload = f.respond("alice", fileInput(onFirst))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "file_expired", gjson.Get(payload, "error.code").String())
	status, _, _ = f.do("alice", http.MethodDelete, "/v1/files/"+onSecond, "", nil)
	require.Equal(t, http.StatusOK, status)
	status, payload = f.respond("alice", fileInput(onSecond))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "file_deleted", gjson.Get(payload, "error.code").String())

	f.repo.getErr = errors.New("db down")
	status, _ = f.respond("alice", fileInput("file-unknown"))
	require.Equal(t, http.StatusServiceUnavailable, status, "查不到归属时不得放行")
	f.repo.getErr = nil
	require.Empty(t, keys(), "被拒绝的请求都不得到达上游")

	// 未登记的 id 与历史引用标注保持原行为。
	status, payload = f.respond("alice", fileInput("file-unknown"))
	require.Equal(t, http.StatusOK, status, payload)
	status, payload = f.respond("alice", `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"x","annotations":[{"type":"file_citation","file_id":"`+onSecond+`","index":0}]}]},{"type":"message","role":"user","content":"summarize the quarterly report"}]`)
	require.Equal(t, http.StatusOK, status, payload)
}

func TestOpenAIFilesResponsesPreviousResponseConflict(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase))
	id := f.mustUpload("alice", "1")
	status, payload := f.respond("alice", fileInput(id)) // 绑定 resp_1 → 账号 1
	require.Equal(t, http.StatusOK, status, payload)
	send := func() (int, string) {
		status, _, payload := f.do("alice", http.MethodPost, "/v1/responses", "application/json",
			strings.NewReader(`{"model":"gpt-5.1","previous_response_id":"resp_1","input":`+fileInput(id)+`}`))
		return status, payload
	}
	status, payload = send()
	require.Equal(t, http.StatusOK, status, payload)
	f.repo.update(id, func(file *service.OpenAIFile) { file.AccountID = 2 })
	before := len(f.fake.responseCalls())
	status, payload = send()
	require.Equal(t, http.StatusBadRequest, status, payload)
	require.Equal(t, "previous_response_id", gjson.Get(payload, "error.param").String())
	require.Len(t, f.fake.responseCalls(), before)
}

type recordingLogSink struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (s *recordingLogSink) WriteLogEvent(event *logger.LogEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := json.Marshal(event)
	_, _ = s.buf.Write(raw)
}

func TestOpenAIFilesNeverLogContent(t *testing.T) {
	account := filesAccount(1, "k1", officialBase)
	account.Name = "official" // 账号名允许进日志；与密钥区分开，下面才能断言密钥没有泄漏
	f := newOpenAIFilesFixture(t, true, account)
	require.NoError(t, logger.Init(logger.InitOptions{Level: "debug", Format: "json", Output: logger.OutputOptions{ToStdout: true}}))
	sink := &recordingLogSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	const marker = "MEDIA-BYTES-MARKER"
	f.mustUpload("alice", marker)
	f.repo.createErr = errors.New("db down")
	contentType, body := uploadForm(formField{"purpose", "user_data"}, formField{"file", marker})
	_, _, _ = f.do("alice", http.MethodPost, "/v1/files", contentType, body)
	contentType, body = uploadForm(formField{"file", marker}, formField{"purpose", "batch"})
	_, _, _ = f.do("alice", http.MethodPost, "/v1/files", contentType, body)
	f.fake.configure(func() { f.fake.uploadStatus = 500 })
	contentType, body = uploadForm(formField{"purpose", "user_data"}, formField{"file", marker})
	_, _, _ = f.do("alice", http.MethodPost, "/v1/files", contentType, body)

	// 历史回放里的内联媒体：成功、上游失败、固定账号失败都不得进日志。
	f.repo.createErr = nil
	f.fake.configure(func() { f.fake.uploadStatus = 0 })
	id := f.mustUpload("alice", marker)
	replay := `[{"type":"message","role":"user","content":[{"type":"input_text","text":"summarize the quarterly report"},{"type":"input_file","file_id":"` + id + `"}]},` +
		`{"type":"video_read_call_output","id":"v","call_id":"c","execution":"server","status":"completed","output":{"frames":[{"timestamp_seconds":0.5,"image_url":"data:image/png;base64,` + marker + `"}],"audio":{"audio_url":"data:audio/wav;base64,` + marker + `"}}}]`
	status, payload := f.respond("alice", replay)
	require.Equal(t, http.StatusOK, status, payload)
	f.fake.responseStatus["k1"] = 500
	status, _ = f.respond("alice", replay)
	require.GreaterOrEqual(t, status, 500)

	sink.mu.Lock()
	defer sink.mu.Unlock()
	require.Contains(t, sink.buf.String(), "openai_files.record_failed", "日志确实被捕获")
	require.NotContains(t, sink.buf.String(), marker)
	require.NotContains(t, sink.buf.String(), "k1\"")
}
