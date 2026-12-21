//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestUsageBillingLockOrderWithLive(t *testing.T) {
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	for _, mode := range []string{"single", "batch", "batch_late_conflict"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			f := newBatchBillingFixture(t, client, 10)
			cmds := f.commands(uuid.NewString(), []batchBillingStep{{balance: 1}, {balance: 2}})
			created := time.Now()
			for _, cmd := range cmds {
				cmd.UsageLog = &service.UsageLog{
					UserID: f.userID, APIKeyID: f.keyA, AccountID: f.accountP,
					RequestID: cmd.RequestID, Model: "gpt-5.1", CreatedAt: created,
				}
			}
			live := service.LiveFrozenSnapshot{Usage: *cmds[0].UsageLog}
			live.Usage.ActualCost = 3
			live.Usage.CacheCreation30mTokens = 7
			live.Usage.CacheCreation12hTokens = 11
			if mode != "batch_late_conflict" {
				live.Usage.RequestID = uuid.NewString()
			}

			// Live 先扣款，等普通结算阻塞在同一用户余额上，再由 Live 写同一天的明细。
			tx := testTx(t)
			var livePID int
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&livePID))
			_, _, err := deductUsageBillingBalance(ctx, tx, f.userID, live.Usage.ActualCost)
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() {
				if mode == "single" {
					_, err := repo.Apply(ctx, cmds[0])
					done <- err
					return
				}
				_, err := repo.ApplyBatch(ctx, cmds)
				done <- err
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			var blocked bool
			for !blocked {
				select {
				case err := <-done:
					t.Fatalf("普通结算未等待余额锁就已返回，错误为 %v", err)
				case <-ticker.C:
					require.NoError(t, integrationDB.QueryRowContext(ctx, `
						SELECT EXISTS (
							SELECT 1 FROM pg_stat_activity
							WHERE $1 = ANY(pg_blocking_pids(pid))
						)`, livePID).Scan(&blocked))
				}
			}

			written, writeErr := writeLiveUsageLogTx(ctx, tx, &live)
			commitErr := tx.Commit()
			billingErr := <-done
			require.NoError(t, writeErr)
			require.True(t, written)
			require.NoError(t, commitErr)
			var cache30m, cache12h int
			require.NoError(t, integrationDB.QueryRowContext(ctx, `
				SELECT cache_creation_30m_tokens, cache_creation_12h_tokens
				FROM usage_logs WHERE request_id = $1 AND api_key_id = $2
			`, live.Usage.RequestID, live.Usage.APIKeyID).Scan(&cache30m, &cache12h))
			require.Equal(t, 7, cache30m)
			require.Equal(t, 11, cache12h)
			state := readBatchBillingState(t, ctx, f)
			if mode == "batch_late_conflict" {
				// 预查后另一事务写入同键明细，整批回滚后可按原有逐笔路径隔离冲突。
				require.ErrorIs(t, billingErr, service.ErrUsageBillingRequestConflict)
				require.Equal(t, "7.00000000", state.balance)
				require.Zero(t, state.dedupRows)
				_, err = repo.Apply(ctx, cmds[0])
				require.ErrorIs(t, err, service.ErrUsageBillingRequestConflict)
				result, err := repo.Apply(ctx, cmds[1])
				require.NoError(t, err)
				require.True(t, result.Applied)
				require.Equal(t, 5.0, *result.NewBalance)
				return
			}
			require.NoError(t, billingErr)
			if mode == "single" {
				require.Equal(t, "6.00000000", state.balance)
				require.Equal(t, 1, state.dedupRows)
			} else {
				require.Equal(t, "4.00000000", state.balance)
				require.Equal(t, 2, state.dedupRows)
			}
			var count int
			require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_logs WHERE api_key_id = $1", f.keyA).Scan(&count))
			require.Equal(t, state.dedupRows+1, count)
		})
	}
}
