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
