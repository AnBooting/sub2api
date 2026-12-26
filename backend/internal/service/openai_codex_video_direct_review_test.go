//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// override 写入管理接口不允许的更短时限。
func (d *directTestEnv) override(edit func(stall, total *int64)) {
	settings := d.svc.codexVideoSettings(context.Background())
	edit(&settings.DirectStallTimeoutSeconds, &settings.DirectUploadTimeoutSeconds)
	d.svc.settingService.codexVideoSettingsCache.Store(&cachedCodexVideoSettings{settings: settings, expiresAt: time.Now().Add(time.Hour)})
}

func directRecord(message, limit string) string {
	return fmt.Sprintf(`{"type":"custom_tool_call_output","call_id":"%%s","output":[{"type":"input_text","text":%q}]}`,
		fmt.Sprintf(`{"video_view_error":%q,"limit":%q}`, message, limit))
}

// 同一响应中两次读取同一个大文件：第二个脚本只回传摘要，由第一个上传。第一个失败时两者给出同样的原因，
// 不能一个说“不要再申请”、另一个说“再次调用”。
func TestCodexVideoDirectDuplicateSharesFailure(t *testing.T) {
	d := newDirectTestEnv(t, "")
	calls := []string{`{"path":"big.mp4","end":4}`, `{"path":"big.mp4","start":4}`}
	d.backend.respond = func([]byte) *http.Response {
		return videoTestStream(videoTestCall("call_1", calls[0]), videoTestCall("call_2", calls[1]))
	}
	rec, _, err := d.send(videoTestBody(), videoTestSend{})
	require.NoError(t, err)
	d.backend.respond = nil
	var items []string
	for i, call := range execCalls(rec) {
		items = append(items, d.execItem(fmt.Sprintf("call_%d", i+1), gjson.Get(call, "input").String()))
	}
	require.Len(t, items, 2)
	digest := strings.Repeat("a", 64)
	view := func(outputs ...string) map[string]string {
		_, _, err := d.send(videoTestBody(append(append([]string{}, items...), outputs...)...), videoTestSend{})
		require.NoError(t, err)
		return videoOutputs(t, d.videoTestEnv)
	}
	for name, tc := range map[string]struct {
		first, want string
		noRepeat    bool
	}{
		"declined": {directRecord("the user declined the upload", codexVideoApprovalLimit), "the user declined the upload", true},
		"stalled":  {directRecord("the upload stalled for 30 seconds", codexVideoDirectFailed), "the upload stalled for 30 seconds", false},
		"413":      {directRecord("the upload failed: 413 Request Entity Too Large", codexVideoDirectFailed), "413 Request Entity Too Large", false},
		"aborted":  {`{"type":"custom_tool_call_output","call_id":"%s","output":"aborted by user after 3s"}`, "the user stopped this call", true},
	} {
		t.Run(name, func(t *testing.T) {
			first, second := fmt.Sprintf(tc.first, "call_1"), videoTestMarker("call_2", digest)
			for _, order := range [][]string{{first, second}, {first, second, videoTestMessage("later")}} {
				got := view(order...)
				require.Contains(t, got[calls[1]], tc.want)
				require.Equal(t, got[calls[0]], got[calls[1]])
				require.Equal(t, tc.noRepeat, strings.Contains(got[calls[1]], "Do not request this upload again"))
				require.NotContains(t, got[calls[1]], "Call video_view again")
			}
		})
	}
	// 第一个成功过、只是映射已不在：仍请模型重新调用。
	require.Contains(t, view(videoTestMarker("call_1", digest), videoTestMarker("call_2", digest))[calls[1]], "Call video_view again")
	// 另一次响应中的失败不影响之后的调用。
	later := d.execItem("call_3", strings.Replace(gjson.Get(items[1], "input").String(), `"call_id":"call_2"`, `"call_id":"call_3"`, 1))
	later = strings.Replace(later, "dup=true;", "dup=false;", 1)
	_, _, err = d.send(videoTestBody(items[0], fmt.Sprintf(directRecord("the user declined the upload", codexVideoApprovalLimit), "call_1"), later, videoTestMarker("call_3", digest)), videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, d.videoTestEnv)[calls[1]], "Call video_view again")
}

// play 模拟模型在每一轮都再次读取同一文件：脚本认得摘要时只回传摘要，否则直传。
func (d *directTestEnv) play(rounds int, video []byte) (outputs []string) {
	d.t.Helper()
	digest := videoTestDigest(video)
	var history []string
	for round := range rounds {
		id := fmt.Sprintf("call_%d", round+1)
		d.backend.respond = func([]byte) *http.Response { return videoTestStream(videoTestCall(id, `{"path":"big.mp4"}`)) }
		rec, _, err := d.send(videoTestBody(history...), videoTestSend{})
		require.NoError(d.t, err)
		script := gjson.Get(execCalls(rec)[0], "input").String()
		_, known, _ := strings.Cut(script, "const known=")
		if known, _, _ = strings.Cut(known, ",dup="); !strings.Contains(known, digest) {
			require.NoError(d.t, d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(directTokenPattern.FindStringSubmatch(script)[1], video)))
		}
		history = append(history, d.execItem(id, script), videoTestMarker(id, digest))
		d.backend.respond = nil
		_, _, err = d.send(videoTestBody(history...), videoTestSend{})
		require.NoError(d.t, err)
		items := inputItems(d.backend.lastInference(d.t), "function_call_output")
		outputs = append(outputs, items[len(items)-1].Get("output").Raw)
	}
	return outputs
}

func TestCodexVideoDirectUnreadableFileIsNotSentAgain(t *testing.T) {
	video := append(videoTestMP4("gone"), make([]byte, 100<<10)...)
	d := newDirectTestEnv(t, "")
	for i := 1; i < 9; i++ {
		d.backend.gone[fmt.Sprintf("file_%08d", i)] = true
	}
	for _, output := range d.play(4, video) {
		require.Contains(t, output, "the video tool does not recognize the uploaded file")
		require.NotContains(t, output, "Call video_view again")
	}
	require.Equal(t, 1, d.backend.uploads())
	d.instance() // 换实例或重启后同样如此
	require.Contains(t, d.play(1, video)[0], "does not recognize")
	require.LessOrEqual(t, d.backend.uploads(), 2)
}

// 曾经读取成功、之后失效的文件可以重新上传；接收上传的实例与读取的实例不必相同。
func TestCodexVideoDirectExpiredFileIsSentAgain(t *testing.T) {
	video := append(videoTestMP4("expired"), make([]byte, 100<<10)...)
	d := newDirectTestEnv(t, "")
	receiver := d.svc
	require.Contains(t, d.play(1, video)[0], "QVVESU8=")
	key := d.cache.key(10, 1, videoTestDigest(video))
	require.JSONEq(t, fmt.Sprintf(`{"id":"file_00000001","size":%d,"duration":8}`, len(video)), d.cache.files[key])

	// receiver 只知道刚上传、还没有读取过；另一个实例读取成功后，它也要承认。
	d.cache.files[key] = fmt.Sprintf(`{"id":"file_00000001","size":%d,"duration":8,"unread":true}`, len(video))
	stale := &codexVideoRestorer{service: receiver, state: receiver.codexVideoState(), account: d.accounts[1], userID: 10}
	stale.store("file:"+stale.owner(videoTestDigest(video)), []byte(d.cache.files[key]), 3600)
	d.instance()
	script, _ := d.offer("call_9", videoTestSend{})
	body := videoTestBody(d.execItem("call_9", script), videoTestMarker("call_9", videoTestDigest(video)))
	_, _, err := d.send(body, videoTestSend{})
	require.NoError(t, err)
	require.NotContains(t, d.cache.files[key], "unread")

	d.backend.gone["file_00000001"] = true
	d.svc = receiver
	script, _ = d.offer("call_10", videoTestSend{})
	body = videoTestBody(d.execItem("call_10", strings.ReplaceAll(script, `{\"path\":\"big.mp4\"}`, `{\"path\":\"big.mp4\",\"end\":3}`)), videoTestMarker("call_10", videoTestDigest(video)))
	_, _, err = d.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, inputItems(d.backend.lastInference(t), "function_call_output")[0].Get("output").String(), "Call video_view again")
	require.Contains(t, d.play(1, video)[0], "QVVESU8=", "重新上传后可以读取")
	require.Equal(t, 2, d.backend.uploads())
}

// 没有该字段的旧映射按曾经读取过处理。
func TestCodexVideoDirectOldMappingIsSentAgain(t *testing.T) {
	d := newDirectTestEnv(t, "")
	digest := strings.Repeat("b", 64)
	d.cache.files[d.cache.key(10, 1, digest)] = `{"id":"file_stale0000","size":9,"duration":8}`
	script, _ := d.offer("call_1", videoTestSend{})
	_, _, err := d.send(videoTestBody(d.execItem("call_1", script), videoTestMarker("call_1", digest)), videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, d.videoTestEnv)[`{"path":"big.mp4"}`], "Call video_view again")
	require.Empty(t, d.cache.files)
}

// 计时器总会睡过头。用虚拟时钟让每次多睡 0.7 毫秒，速率仍须达到设定值；空闲之后也不能突发。
func TestCodexVideoPacerReachesTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, limit := range []int64{4 << 20, 50 << 20, 200 << 20} {
			var pacer codexVideoPacer
			run := func(span time.Duration) float64 {
				sent, started := 0, time.Now()
				for time.Since(started) < span {
					before := time.Now()
					require.NoError(t, pacer.wait(context.Background(), 32<<10, limit))
					if sent += 32 << 10; time.Now().After(before) {
						time.Sleep(700 * time.Microsecond)
					}
				}
				return float64(sent) / float64(limit) / time.Since(started).Seconds()
			}
			require.InDelta(t, 1, run(2*time.Second), 0.03, "limit %d", limit)
			time.Sleep(time.Minute)
			require.LessOrEqual(t, run(100*time.Millisecond), 1.35, "空闲后最多补 20 毫秒")
		}
	})
}

// 限速确实作用于上传。
func TestCodexVideoDirectUploadIsPaced(t *testing.T) {
	d := newDirectTestEnv(t, `{"direct_max_bytes_per_second":1048576}`)
	_, token := d.offer("call_1", videoTestSend{})
	started := time.Now()
	require.NoError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(token, append(videoTestMP4("paced"), make([]byte, 400<<10)...))))
	require.Greater(t, time.Since(started), 280*time.Millisecond)
}

// directGateBackend 在指定的上游步骤停住：等 delay，或直到请求被取消。
type directGateBackend struct {
	*videoTestBackend
	at    func(*http.Request) bool
	delay time.Duration
}

func (b directGateBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	if b.at(req) {
		select {
		case <-time.After(b.delay):
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	return b.videoTestBackend.Do(req, proxy, id, n)
}

// 等待上游的时间不算客户端停滞，但仍受总时限约束。
func TestCodexVideoDirectUpstreamDelayIsNotAStall(t *testing.T) {
	video := append(videoTestMP4("upstream"), make([]byte, 200<<10)...)
	for name, at := range map[string]func(*http.Request) bool{
		"create": func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/files") },
		"put":    func(r *http.Request) bool { return r.Method == http.MethodPut },
	} {
		for _, hang := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/hang=%t", name, hang), func(t *testing.T) {
				d := newDirectTestEnv(t, "")
				_, token := d.offer("call_1", videoTestSend{})
				d.override(func(stall, total *int64) {
					if *stall = 1; hang {
						*total = 2
					}
				})
				delay := 1300 * time.Millisecond
				if hang {
					delay = time.Minute
				}
				d.svc.httpUpstream = directGateBackend{d.backend, at, delay}
				started := time.Now()
				err := d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(token, video))
				if !hang {
					require.NoError(t, err)
					return
				}
				requireUploadError(t, err, 408, "longer than the current limit of 2 seconds")
				require.Less(t, time.Since(started), 5*time.Second)
			})
		}
	}
}

// directWireBackend 用真实的 http.Transport 发送 PUT。
type directWireBackend struct {
	*videoTestBackend
	transport *http.Transport
	target    string
}

func (b directWireBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	if req.Method != http.MethodPut {
		return b.videoTestBackend.Do(req, proxy, id, n)
	}
	req.URL, _ = url.Parse(b.target)
	return b.transport.RoundTrip(req)
}

// 内容不符时，上游在线路上也收不到完整的文件。
func TestCodexVideoDirectWithholdsLastPartOnTheWire(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, good := range []bool{true, false} {
			t.Run(fmt.Sprintf("h2=%t/good=%t", h2, good), func(t *testing.T) {
				var received atomic.Int64
				var complete atomic.Bool
				finished := make(chan struct{})
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(finished)
					n, err := io.Copy(io.Discard, r.Body)
					received.Store(n)
					complete.Store(err == nil)
					w.WriteHeader(http.StatusCreated)
				}))
				server.EnableHTTP2 = h2
				server.StartTLS()
				defer server.Close()
				transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: h2} //nolint:gosec // 测试服务器
				defer transport.CloseIdleConnections()
				d := newDirectTestEnv(t, "")
				_, token := d.offer("call_1", videoTestSend{})
				d.svc.httpUpstream = directWireBackend{d.backend, transport, server.URL}
				video := append(videoTestMP4("wire"), make([]byte, 100<<10)...)
				upload := directUpload(token, video)
				if !good {
					changed := bytes.Clone(video)
					changed[0x900]++
					upload.Body = bytes.NewReader(changed)
				}
				err := d.svc.ReceiveCodexVideoUpload(context.Background(), upload)
				<-finished
				if good {
					require.NoError(t, err)
					require.True(t, complete.Load())
					require.Equal(t, int64(len(video)), received.Load())
					return
				}
				requireUploadError(t, err, 400, "does not match its SHA-256")
				require.False(t, complete.Load())
				require.Less(t, received.Load(), int64(len(video)))
				require.Zero(t, d.finished())
			})
		}
	}
}

func TestCodexVideoDirectChecksCurrentLimitAndAccount(t *testing.T) {
	ctx := context.Background()
	video := append(videoTestMP4("late"), make([]byte, 100<<10)...)
	d := newDirectTestEnv(t, "")
	_, token := d.offer("call_1", videoTestSend{})
	require.NoError(t, d.svc.settingService.UpdateCodexVideoViewSettings(ctx, codexVideoChanges(t, `{"direct_max_bytes":1000}`)))
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 413, "the current limit is 1000 bytes")

	for name, edit := range map[string]func(*Account){
		"api key":        func(a *Account) { a.Type = AccountTypeAPIKey },
		"other platform": func(a *Account) { a.Platform = PlatformAnthropic },
		"disabled":       func(a *Account) { a.Status = StatusDisabled },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDirectTestEnv(t, "")
			_, token := d.offer("call_1", videoTestSend{})
			edit(d.accounts[1])
			requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 409, "no longer available")
			require.Zero(t, d.backend.uploads())
		})
	}
}
