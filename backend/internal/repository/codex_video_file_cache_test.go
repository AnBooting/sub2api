package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestCodexVideoFileCacheIsScopedToUserAndAccount(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache, ok := NewGatewayCache(client).(service.CodexVideoFileCache)
	require.True(t, ok, "生产缓存必须实现该能力")
	ctx := context.Background()

	require.NoError(t, cache.SetCodexVideoFile(ctx, 1, 2, "abc", "file_1", time.Hour))
	for _, tc := range []struct {
		user, account int64
		sha, want     string
	}{{1, 2, "abc", "file_1"}, {9, 2, "abc", ""}, {1, 9, "abc", ""}, {1, 2, "xyz", ""}, {12, 0, "abc", ""}} {
		got, err := cache.GetCodexVideoFile(ctx, tc.user, tc.account, tc.sha)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	require.Equal(t, time.Hour, server.TTL("codex_video_file:1:2:abc"))
	require.NoError(t, cache.DeleteCodexVideoFile(ctx, 1, 2, "abc"))
	require.Empty(t, server.Keys())
}

func TestCodexVideoUploadPermitIsTakenOnce(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache, ok := NewGatewayCache(client).(service.CodexVideoUploadPermits)
	require.True(t, ok, "生产缓存必须实现该能力")
	ctx := context.Background()

	require.NoError(t, cache.SetCodexVideoUpload(ctx, "abc", "permit", time.Minute))
	require.Equal(t, time.Minute, server.TTL("codex_video_upload:abc"))
	for _, tc := range []struct {
		take bool
		want string
	}{{false, "permit"}, {true, "permit"}, {true, ""}, {false, ""}} {
		got, err := cache.GetCodexVideoUpload(ctx, "abc", tc.take)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	require.NoError(t, cache.SetCodexVideoUpload(ctx, "abc", "permit", time.Minute))
	server.FastForward(61 * time.Second)
	got, err := cache.GetCodexVideoUpload(ctx, "abc", true)
	require.NoError(t, err)
	require.Empty(t, got, "过期")
}
