package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// 只保存文件标识、大小与时长，不保存媒体内容。键同时包含用户与账号，不同用户之间不会命中对方的文件。
func codexVideoFileKey(userID, accountID int64, sha256Hex string) string {
	return fmt.Sprintf("codex_video_file:%d:%d:%s", userID, accountID, sha256Hex)
}

func (c *gatewayCache) GetCodexVideoFile(ctx context.Context, userID, accountID int64, sha256Hex string) (string, error) {
	mapping, err := c.rdb.Get(ctx, codexVideoFileKey(userID, accountID, sha256Hex)).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return mapping, err
}

func (c *gatewayCache) SetCodexVideoFile(ctx context.Context, userID, accountID int64, sha256Hex, mapping string, ttl time.Duration) error {
	return c.rdb.Set(ctx, codexVideoFileKey(userID, accountID, sha256Hex), mapping, ttl).Err()
}

func (c *gatewayCache) DeleteCodexVideoFile(ctx context.Context, userID, accountID int64, sha256Hex string) error {
	return c.rdb.Del(ctx, codexVideoFileKey(userID, accountID, sha256Hex)).Err()
}

// 直传许可以令牌的摘要为键，因此 Redis 中没有可直接使用的令牌。值只含归属与上限，不含上游凭据。
func codexVideoUploadKey(tokenDigest string) string { return "codex_video_upload:" + tokenDigest }

func (c *gatewayCache) SetCodexVideoUpload(ctx context.Context, tokenDigest, permit string, ttl time.Duration) error {
	return c.rdb.Set(ctx, codexVideoUploadKey(tokenDigest), permit, ttl).Err()
}

// GetCodexVideoUpload 读取许可，没有时返回空；take 为 true 时同时删除，并发调用中只有一个能取得。
func (c *gatewayCache) GetCodexVideoUpload(ctx context.Context, tokenDigest string, take bool) (string, error) {
	read := c.rdb.Get
	if take {
		read = c.rdb.GetDel
	}
	permit, err := read(ctx, codexVideoUploadKey(tokenDigest)).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return permit, err
}
