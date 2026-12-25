package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// openAIFileRepository 是 openai_files 表的 raw SQL 仓储。
type openAIFileRepository struct {
	db sqlExecutor
	// begin 用于需要事务级用户锁的配额操作。
	begin *sql.DB
}

func NewOpenAIFileRepository(db *sql.DB) service.OpenAIFileRepository {
	return &openAIFileRepository{db: db, begin: db}
}

const openAIFileColumns = `
	id, user_id, api_key_id, group_id, account_id, upstream_file_id, filename, mime,
	bytes, purpose, sha256, status, created_at, expires_at, deleted_at`

func (r *openAIFileRepository) Create(ctx context.Context, file *service.OpenAIFile, leaseID int64) error {
	const query = `
WITH released AS (DELETE FROM openai_file_uploads WHERE id = $14)
INSERT INTO openai_files (
	user_id, api_key_id, group_id, account_id, upstream_file_id, filename, mime,
	bytes, purpose, sha256, status, created_at, expires_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`
	_, err := r.db.ExecContext(ctx, query,
		file.UserID, file.APIKeyID, file.GroupID, file.AccountID, file.UpstreamFileID,
		openAIFileText(file.Filename), openAIFileText(file.MIME),
		file.Bytes, file.Purpose, file.SHA256, file.Status, file.CreatedAt.UTC(), file.ExpiresAt, leaseID,
	)
	return err
}

func (r *openAIFileRepository) GetByUpstreamIDs(ctx context.Context, ids []string) ([]*service.OpenAIFile, error) {
	// NUL 不可能出现在已登记的 id 里，却会让整条查询报错；同样剔除非法 UTF-8。
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == openAIFileText(id) {
			valid = append(valid, id)
		}
	}
	return r.query(ctx, `SELECT `+openAIFileColumns+` FROM openai_files WHERE upstream_file_id = ANY($1) ORDER BY id`, pq.Array(valid))
}

func (r *openAIFileRepository) ListByUser(ctx context.Context, q service.OpenAIFileListQuery) ([]*service.OpenAIFile, error) {
	direction, comparison := "DESC", "<"
	if q.Ascending {
		direction, comparison = "ASC", ">"
	}
	var afterCreatedAt *time.Time
	var afterID int64
	if q.After != nil {
		afterCreatedAt, afterID = &q.After.CreatedAt, q.After.ID
	}
	query := `SELECT ` + openAIFileColumns + ` FROM openai_files
WHERE user_id = $1 AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at > $2)
	AND ($3 = '' OR purpose = $3)
	AND ($4::timestamptz IS NULL OR (created_at, id) ` + comparison + ` ($4::timestamptz, $5))
ORDER BY created_at ` + direction + `, id ` + direction + `
LIMIT $6`
	return r.query(ctx, query, q.UserID, q.Now.UTC(), q.Purpose, afterCreatedAt, afterID, q.Limit)
}

func (r *openAIFileRepository) MarkDeleted(ctx context.Context, id int64, deletedAt time.Time) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE openai_files SET status = $2, deleted_at = $3 WHERE id = $1 AND deleted_at IS NULL`,
		id, service.OpenAIFileStatusDeleted, deletedAt.UTC())
	return err
}

func (r *openAIFileRepository) LatestActiveAccountID(ctx context.Context, userID int64, groupID *int64, now time.Time) (int64, error) {
	files, err := r.query(ctx, `SELECT `+openAIFileColumns+` FROM openai_files
WHERE user_id = $1 AND group_id IS NOT DISTINCT FROM $2 AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at > $3)
ORDER BY created_at DESC, id DESC
LIMIT 1`, userID, groupID, now.UTC())
	if err != nil || len(files) == 0 {
		return 0, err
	}
	return files[0].AccountID, nil
}

// withUserQuota 在事务级用户锁内读取该用户的占用并执行 change。锁保证同一用户的配额判定
// 逐个进行；占用在取得锁之后的语句里读取，能看到先前持锁者已提交的结果。
func (r *openAIFileRepository) withUserQuota(
	ctx context.Context, req service.OpenAIFileUploadLeaseRequest, ownLease int64,
	change func(tx *sql.Tx, uploads, files, bytes int64) error,
) error {
	tx, err := r.begin.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('openai_files_quota:' || $1::bigint::text, 0))`, req.UserID); err != nil {
		return err
	}
	var uploads, files, bytes int64
	if err := tx.QueryRowContext(ctx, `
SELECT u.uploads, f.files + u.uploads, f.bytes + u.bytes
FROM (SELECT COUNT(*) AS files, COALESCE(SUM(bytes), 0)::bigint AS bytes FROM openai_files
	WHERE user_id = $1 AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at > $2) AND NOT (account_id = ANY($4))) f,
	(SELECT COUNT(*) AS uploads, COALESCE(SUM(bytes), 0)::bigint AS bytes FROM openai_file_uploads
	WHERE user_id = $1 AND expires_at > $2 AND id <> $3) u`, req.UserID, req.Now.UTC(), ownLease, pq.Array(append([]int64{}, req.IgnoredAccountIDs...))).Scan(&uploads, &files, &bytes); err != nil {
		return err
	}
	if err := change(tx, uploads, files, bytes); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *openAIFileRepository) AcquireUploadLease(ctx context.Context, req service.OpenAIFileUploadLeaseRequest) (leaseID, quotaLeft int64, err error) {
	err = r.withUserQuota(ctx, req, 0, func(tx *sql.Tx, uploads, files, bytes int64) error {
		switch {
		case req.MaxUploads > 0 && uploads >= req.MaxUploads:
			return service.ErrOpenAIFileUserUploads
		case req.MaxFiles > 0 && files >= req.MaxFiles:
			return service.ErrOpenAIFileUserFiles
		case req.MaxBytes > 0 && (bytes >= req.MaxBytes || req.Bytes > req.MaxBytes-bytes):
			return service.ErrOpenAIFileUserBytes
		}
		if req.MaxBytes > 0 {
			quotaLeft = req.MaxBytes - bytes
		}
		// 顺带清掉该用户因进程崩溃遗留的占位。
		if _, err := tx.ExecContext(ctx, `DELETE FROM openai_file_uploads WHERE user_id = $1 AND expires_at <= $2`, req.UserID, req.Now.UTC()); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO openai_file_uploads (user_id, bytes, created_at, expires_at) VALUES ($1, $2, $3, $4) RETURNING id`,
			req.UserID, req.Bytes, req.Now.UTC(), req.ExpiresAt.UTC()).Scan(&leaseID)
	})
	return leaseID, quotaLeft, err
}

func (r *openAIFileRepository) ReserveUploadBytes(ctx context.Context, leaseID int64, req service.OpenAIFileUploadLeaseRequest) error {
	return r.withUserQuota(ctx, req, leaseID, func(tx *sql.Tx, _, _, bytes int64) error {
		if req.MaxBytes > 0 && req.Bytes > req.MaxBytes-bytes {
			return service.ErrOpenAIFileUserBytes
		}
		result, err := tx.ExecContext(ctx, `UPDATE openai_file_uploads SET bytes = $2, expires_at = $3 WHERE id = $1`, leaseID, req.Bytes, req.ExpiresAt.UTC())
		if err != nil {
			return err
		}
		if updated, err := result.RowsAffected(); err != nil || updated == 0 {
			return errors.Join(errors.New("openai file upload lease expired"), err)
		}
		return nil
	})
}

func (r *openAIFileRepository) ActiveFileAccountIDs(ctx context.Context, userID int64, now time.Time) (ids []int64, err error) {
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT account_id FROM openai_files
WHERE user_id = $1 AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at > $2)`, userID, now.UTC())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *openAIFileRepository) ReleaseUploadLease(ctx context.Context, leaseID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM openai_file_uploads WHERE id = $1`, leaseID)
	return err
}

func (r *openAIFileRepository) query(ctx context.Context, query string, args ...any) ([]*service.OpenAIFile, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var files []*service.OpenAIFile
	for rows.Next() {
		var file service.OpenAIFile
		if err := rows.Scan(
			&file.ID, &file.UserID, &file.APIKeyID, &file.GroupID, &file.AccountID, &file.UpstreamFileID,
			&file.Filename, &file.MIME, &file.Bytes, &file.Purpose, &file.SHA256, &file.Status,
			&file.CreatedAt, &file.ExpiresAt, &file.DeletedAt,
		); err != nil {
			return nil, err
		}
		files = append(files, &file)
	}
	return files, rows.Err()
}

// openAIFileText 去掉 PostgreSQL TEXT 不接受的字节；这些值来自客户端的 multipart 头。
func openAIFileText(value string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(value, "\uFFFD"), "\x00", "")
}
