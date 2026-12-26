//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

var openAIFileTestColumns = []string{"id", "user_id", "api_key_id", "group_id", "account_id", "upstream_file_id", "filename", "mime",
	"bytes", "purpose", "sha256", "status", "created_at", "expires_at", "deleted_at"}

func TestOpenAIFileRepository(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewOpenAIFileRepository(db)
	ctx, at := context.Background(), time.Unix(1_700_000_000, 0).UTC()

	// 客户端文件名中的 NUL 与非法 UTF-8 会让 PostgreSQL 拒绝整行，进而误删已上传的文件。
	mock.ExpectExec(`WITH released AS \(DELETE FROM openai_file_uploads WHERE id = \$14\)\s+INSERT INTO openai_files`).
		WithArgs(int64(1), int64(2), nil, int64(3), "file-a", "a\uFFFDb.mp4", "video/mp4", int64(5), "user_data", "sum", "processed", at, nil, int64(77)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, repo.Create(ctx, &service.OpenAIFile{UserID: 1, APIKeyID: 2, AccountID: 3, UpstreamFileID: "file-a", Filename: "a\xff\x00b.mp4",
		MIME: "video/mp4", Bytes: 5, Purpose: "user_data", SHA256: "sum", Status: "processed", CreatedAt: at}, 77))

	mock.ExpectQuery(`WHERE upstream_file_id = ANY\(\$1\)`).WithArgs(pq.Array([]string{"file-a"})).
		WillReturnRows(sqlmock.NewRows(openAIFileTestColumns).AddRow(int64(7), int64(1), int64(2), int64(9), int64(3), "file-a", "a", "m", int64(5), "user_data", "sum", "deleted", at, nil, at))
	files, err := repo.GetByUpstreamIDs(ctx, []string{"file-a", "file-\x00"})
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, int64(9), *files[0].GroupID)
	require.Nil(t, files[0].ExpiresAt)
	require.NotNil(t, files[0].DeletedAt, "已删除的行仍要返回，供归属判断")

	mock.ExpectQuery(`WHERE user_id = \$1 AND deleted_at IS NULL.*\(created_at, id\) > .*ORDER BY created_at ASC, id ASC`).
		WithArgs(int64(1), at, "user_data", at, int64(7), 3).WillReturnRows(sqlmock.NewRows(openAIFileTestColumns))
	_, err = repo.ListByUser(ctx, service.OpenAIFileListQuery{UserID: 1, Purpose: "user_data", Ascending: true, Limit: 3, After: files[0], Now: at})
	require.NoError(t, err)

	mock.ExpectQuery(`WHERE user_id = \$1 AND group_id IS NOT DISTINCT FROM \$2 AND deleted_at IS NULL AND \(expires_at IS NULL OR expires_at > \$3\)\s+ORDER BY created_at DESC, id DESC\s+LIMIT 1`).
		WithArgs(int64(1), nil, at).WillReturnRows(sqlmock.NewRows(openAIFileTestColumns))
	latest, err := repo.LatestActiveAccountID(ctx, 1, nil, at)
	require.NoError(t, err)
	require.Zero(t, latest)

	mock.ExpectExec(`UPDATE openai_files SET status = \$2, deleted_at = \$3 WHERE id = \$1 AND deleted_at IS NULL`).
		WithArgs(int64(7), "deleted", at).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.MarkDeleted(ctx, 7, at))
	require.NoError(t, mock.ExpectationsWereMet())
}
