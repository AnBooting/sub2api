//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAIFileRepository_Lifecycle(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	repo := &openAIFileRepository{db: tx}
	now := time.Now().UTC().Truncate(time.Microsecond)
	suffix := fmt.Sprint(time.Now().UnixNano())
	userID, groupID := int64(920001), int64(42)

	create := func(name string, owner int64, createdAt time.Time, expiresAt *time.Time) string {
		id := "file-" + name + suffix
		require.NoError(t, repo.Create(ctx, &service.OpenAIFile{
			UserID: owner, APIKeyID: 5, GroupID: &groupID, AccountID: 99, UpstreamFileID: id, Filename: name, MIME: "video/mp4",
			Bytes: 7, Purpose: service.OpenAIFilePurposeUserData, SHA256: "sum", Status: "processed", CreatedAt: createdAt, ExpiresAt: expiresAt,
		}, 0))
		return id
	}
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	first := create("a", userID, now.Add(-time.Hour), &future)
	second := create("b", userID, now, nil)
	third := create("c", userID, now, nil) // 与 b 同一时刻，靠 id 分页
	expired := create("expired", userID, now, &past)
	foreign := create("foreign", userID+1, now, nil)

	files, err := repo.GetByUpstreamIDs(ctx, []string{first, expired, foreign, "file-unknown", "bad\x00id"})
	require.NoError(t, err)
	require.Len(t, files, 3, "过期与他人的文件都要能认出归属")
	require.Equal(t, []any{userID, int64(5), groupID, int64(99), int64(7), "video/mp4"},
		[]any{files[0].UserID, files[0].APIKeyID, *files[0].GroupID, files[0].AccountID, files[0].Bytes, files[0].MIME})
	require.True(t, files[0].ExpiresAt.Equal(future))

	list := func(q service.OpenAIFileListQuery) (ids []string) {
		q.UserID, q.Now = userID, now
		if q.Limit == 0 {
			q.Limit = 10
		}
		rows, err := repo.ListByUser(ctx, q)
		require.NoError(t, err)
		for _, row := range rows {
			ids = append(ids, row.UpstreamFileID)
		}
		return ids
	}
	require.Equal(t, []string{third, second, first}, list(service.OpenAIFileListQuery{}))
	require.Equal(t, []string{first, second}, list(service.OpenAIFileListQuery{Ascending: true, Limit: 2}))
	cursor, err := repo.GetByUpstreamIDs(ctx, []string{second})
	require.NoError(t, err)
	require.Equal(t, []string{third}, list(service.OpenAIFileListQuery{Ascending: true, After: cursor[0]}))
	require.Equal(t, []string{first}, list(service.OpenAIFileListQuery{After: cursor[0]}))
	require.Empty(t, list(service.OpenAIFileListQuery{Purpose: "batch"}))

	latest, err := repo.LatestActiveAccountID(ctx, userID, &groupID, now)
	require.NoError(t, err)
	require.Equal(t, int64(99), latest)
	latest, err = repo.LatestActiveAccountID(ctx, userID, nil, now)
	require.NoError(t, err)
	require.Zero(t, latest, "其他分组（含未分组）的文件不参与")

	require.NoError(t, repo.MarkDeleted(ctx, cursor[0].ID, now))
	require.NoError(t, repo.MarkDeleted(ctx, cursor[0].ID, now.Add(time.Hour)))
	deleted, err := repo.GetByUpstreamIDs(ctx, []string{second})
	require.NoError(t, err)
	require.Equal(t, service.OpenAIFileStatusDeleted, deleted[0].Status)
	require.True(t, deleted[0].DeletedAt.Equal(now), "重复删除不改写首次删除时间")
	require.Equal(t, []string{third, first}, list(service.OpenAIFileListQuery{}))

	// 最后执行：唯一冲突会使事务进入失败状态。
	require.Error(t, repo.Create(ctx, &service.OpenAIFile{UserID: userID + 1, UpstreamFileID: first, CreatedAt: now}, 0))
}

// 配额判定依赖真实的事务锁，因此用独立连接并发执行，结束后清理自己的行。
func TestOpenAIFileRepository_ConcurrentQuota(t *testing.T) {
	ctx := context.Background()
	repo := NewOpenAIFileRepository(integrationDB)
	suffix := fmt.Sprint(time.Now().UnixNano())
	const userID, other, callers = int64(920101), int64(920102), 24
	cleanup := func() {
		for _, table := range []string{"openai_files", "openai_file_uploads"} {
			_, err := integrationDB.ExecContext(ctx, `DELETE FROM `+table+` WHERE user_id IN ($1, $2)`, userID, other)
			require.NoError(t, err)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	request := func(user int64) service.OpenAIFileUploadLeaseRequest {
		now := time.Now()
		return service.OpenAIFileUploadLeaseRequest{UserID: user, Now: now, ExpiresAt: now.Add(time.Hour)}
	}
	// each 并发执行 run，返回按结果错误计数。
	each := func(run func(i int) error) map[error]int {
		var wg sync.WaitGroup
		var mu sync.Mutex
		count := map[error]int{}
		start := make(chan struct{})
		for i := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := run(i)
				for _, known := range []error{service.ErrOpenAIFileUserUploads, service.ErrOpenAIFileUserFiles, service.ErrOpenAIFileUserBytes} {
					if errors.Is(err, known) {
						err = known
					}
				}
				mu.Lock()
				defer mu.Unlock()
				count[err]++
			}()
		}
		close(start)
		wg.Wait()
		return count
	}
	leases := make([]int64, callers)
	acquire := func(change func(*service.OpenAIFileUploadLeaseRequest)) func(int) error {
		return func(i int) (err error) {
			req := request(userID)
			change(&req)
			leases[i], _, err = repo.AcquireUploadLease(ctx, req)
			return err
		}
	}

	require.Equal(t, map[error]int{nil: 4, service.ErrOpenAIFileUserUploads: callers - 4},
		each(acquire(func(req *service.OpenAIFileUploadLeaseRequest) { req.MaxUploads = 4 })))
	otherLease, _, err := repo.AcquireUploadLease(ctx, func() service.OpenAIFileUploadLeaseRequest { r := request(other); r.MaxUploads = 1; return r }())
	require.NoError(t, err, "限制按用户计算")
	require.NoError(t, repo.ReleaseUploadLease(ctx, otherLease))
	cleanup()
	require.Equal(t, map[error]int{nil: 5, service.ErrOpenAIFileUserFiles: callers - 5},
		each(acquire(func(req *service.OpenAIFileUploadLeaseRequest) { req.MaxFiles = 5 })))
	cleanup()

	// 全部占位成功后同时以确切大小占用字节配额，再登记：登记与删除占位是原子的，总量不变。
	require.Equal(t, map[error]int{nil: callers}, each(acquire(func(*service.OpenAIFileUploadLeaseRequest) {})))
	const maxBytes, size = int64(1000), int64(300)
	require.Equal(t, map[error]int{nil: 3, service.ErrOpenAIFileUserBytes: callers - 3}, each(func(i int) error {
		req := request(userID)
		req.MaxBytes, req.Bytes = maxBytes, size
		if err := repo.ReserveUploadBytes(ctx, leases[i], req); err != nil {
			return errors.Join(err, repo.ReleaseUploadLease(ctx, leases[i]))
		}
		return repo.Create(ctx, &service.OpenAIFile{UserID: userID, UpstreamFileID: fmt.Sprintf("file-q%d-%s", i, suffix), Bytes: size,
			Purpose: "user_data", Status: "processed", CreatedAt: time.Now()}, leases[i])
	}))
	var uploads, stored int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM openai_file_uploads WHERE user_id = $1`, userID).Scan(&uploads))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COALESCE(SUM(bytes), 0) FROM openai_files WHERE user_id = $1`, userID).Scan(&stored))
	require.Equal(t, []int64{0, 900}, []int64{uploads, stored})

	req := request(userID)
	req.MaxBytes, req.MaxFiles = maxBytes, 4
	lease, left, err := repo.AcquireUploadLease(ctx, req)
	require.NoError(t, err)
	require.Equal(t, int64(100), left)
	_, _, err = repo.AcquireUploadLease(ctx, req)
	require.ErrorIs(t, err, service.ErrOpenAIFileUserFiles, "进行中的上传占一个文件名额")

	// 进程崩溃遗留的占位到期后不再计入，并在下次申请时清掉。
	ignoring := req
	ignoring.IgnoredAccountIDs, ignoring.MaxFiles = []int64{0, 77}, 2
	lenient, left, err := repo.AcquireUploadLease(ctx, ignoring)
	require.NoError(t, err, "不可用账号上的文件不计入配额")
	require.Equal(t, maxBytes, left)
	require.NoError(t, repo.ReleaseUploadLease(ctx, lenient))
	accounts, err := repo.ActiveFileAccountIDs(ctx, userID, time.Now())
	require.NoError(t, err)
	require.Equal(t, []int64{0}, accounts)

	later := req
	later.Now = req.ExpiresAt.Add(time.Second)
	later.ExpiresAt = later.Now.Add(time.Hour)
	next, _, err := repo.AcquireUploadLease(ctx, later)
	require.NoError(t, err)
	require.Error(t, repo.ReserveUploadBytes(ctx, lease, req), "到期被清掉的占位不能继续使用")
	require.NoError(t, repo.ReleaseUploadLease(ctx, next))
}

func TestOpenAIFilesSettingsCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	repo := NewSettingRepository(testEntClient(t)).(*settingRepository)
	key := fmt.Sprintf("openai_files_cas_%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = repo.Delete(ctx, key) })
	swap := func(old *string, value string) bool {
		saved, err := repo.CompareAndSwap(ctx, key, old, value)
		require.NoError(t, err)
		return saved
	}
	a, b := "a", "b"
	require.False(t, swap(&a, "x"), "键不存在")
	require.True(t, swap(nil, a))
	require.False(t, swap(nil, "x"), "键已存在")
	require.False(t, swap(&b, "x"))
	require.True(t, swap(&a, b))
	value, err := repo.GetValue(ctx, key)
	require.NoError(t, err)
	require.Equal(t, b, value)
}
