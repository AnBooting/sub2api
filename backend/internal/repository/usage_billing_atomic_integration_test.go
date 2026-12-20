//go:build integration

package repository

import (
	"context"
	"database/sql"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestGatewayUsageBilling_LogTimeoutRollsBackAndRetryChargesOnce(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	f := newBatchBillingFixture(t, client, 10)
	dsn, err := url.Parse(integrationDSN)
	require.NoError(t, err)
	q := dsn.Query()
	q.Set("lock_timeout", "100ms")
	dsn.RawQuery = q.Encode()
	db, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	defer db.Close()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	newGateway := func() (*service.GatewayService, *service.UsageBillingLaneCombiner) {
		billing := service.NewUsageBillingLaneCombiner(NewUsageBillingRepository(client, db))
		svc := service.NewGatewayService(nil, nil, NewUsageLogRepository(client, db), billing,
			nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil, nil,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		return svc, billing
	}
	svc, lane := newGateway()
	t.Cleanup(lane.Stop)
	input := &service.RecordUsageInput{
		Result: &service.ForwardResult{
			RequestID: uuid.NewString(), Model: "claude-sonnet-4",
			Usage: service.ClaudeUsage{InputTokens: 1000, OutputTokens: 200},
		},
		APIKey: &service.APIKey{ID: f.keyA}, User: &service.User{ID: f.userID},
		Account: &service.Account{ID: f.accountP}, UserAgent: "atomic-billing-test",
	}
	before := readBatchBillingState(t, ctx, f)
	lock := testTx(t)
	_, err = lock.ExecContext(ctx, "LOCK TABLE usage_logs IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	for range 2 {
		err = svc.RecordUsage(ctx, input)
		var pgErr *pq.Error
		require.ErrorAs(t, err, &pgErr)
		require.Equal(t, pq.ErrorCode("55P03"), pgErr.Code)
		require.Equal(t, before, readBatchBillingState(t, ctx, f), "a failed usage insert must roll back the ledger and all charges")
	}
	require.NoError(t, lock.Rollback())
	require.NoError(t, svc.RecordUsage(ctx, input))
	lane.Stop()
	// Replay through a fresh gateway and lane. Only the durable ledger can deduplicate it.
	restarted, freshLane := newGateway()
	defer freshLane.Stop()
	require.NoError(t, restarted.RecordUsage(ctx, input))
	var rows int
	var amount, charged float64
	var agent string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		SELECT COUNT(*), SUM(l.actual_cost), 10 - MIN(u.balance), MIN(l.user_agent)
		FROM usage_billing_dedup d
		JOIN usage_logs l USING (request_id, api_key_id)
		JOIN users u ON u.id = l.user_id
		WHERE d.api_key_id = $1`, f.keyA).Scan(&rows, &amount, &charged, &agent))
	require.Equal(t, 1, rows)
	require.Positive(t, amount)
	require.Equal(t, amount, charged)
	require.Equal(t, input.UserAgent, agent)
}

func TestUsageBillingAtomic_LongRequestIDs(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	ids := []string{
		strings.Repeat("r", 65),
		service.StableGrokVideoBillingRequestID(strings.Repeat("v", 129)),
		strings.Repeat("r", 255),
	}
	for _, mode := range []string{"single", "batch"} {
		t.Run(mode, func(t *testing.T) {
			f := newBatchBillingFixture(t, client, 10)
			cmds := f.commands("long", []batchBillingStep{{balance: 1}, {balance: 2}, {balance: 3}})
			for i, cmd := range cmds {
				cmd.RequestID = ids[i]
				cmd.UsageLog = &service.UsageLog{
					UserID: f.userID, APIKeyID: f.keyA, AccountID: f.accountP,
					RequestID: ids[i], Model: "gpt-5.1",
				}
			}

			for _, first := range []bool{true, false} {
				if mode == "single" {
					for _, cmd := range cmds {
						result, err := repo.Apply(ctx, cmd)
						require.NoError(t, err)
						require.Equal(t, first, result.Applied)
					}
				} else {
					outcomes, err := repo.ApplyBatch(ctx, cmds)
					require.NoError(t, err)
					require.Len(t, outcomes, len(ids))
					for _, outcome := range outcomes {
						require.NoError(t, outcome.Err)
						require.Equal(t, first, outcome.Result.Applied)
					}
				}
			}

			var stored []string
			var charged, logged float64
			require.NoError(t, integrationDB.QueryRowContext(ctx, `
				SELECT array_agg(l.request_id ORDER BY length(l.request_id)), 10 - MIN(u.balance), SUM(l.actual_cost)
				FROM usage_billing_dedup d JOIN usage_logs l USING (request_id, api_key_id)
				JOIN users u ON u.id = l.user_id WHERE d.api_key_id = $1`, f.keyA).Scan(pq.Array(&stored), &charged, &logged))
			require.Equal(t, ids, stored)
			require.Equal(t, 6.0, charged)
			require.Equal(t, charged, logged)
		})
	}
}

func TestUsageBillingAtomicBatch_ConflictReplayAndFreeUsage(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	f := newBatchBillingFixture(t, client, 10)
	cmds := f.commands(uuid.NewString(), []batchBillingStep{
		{balance: 4, keyQuota: 4, accountQuota: 4},
		{balance: 0.000078125, keyQuota: 0.000078125, accountQuota: 0.000078125},
		{subscription: 1.5},
		{},
	})
	for _, cmd := range cmds {
		cmd.Model = "gpt-5.1"
		cmd.InputTokens = 25
		cmd.UsageLog = &service.UsageLog{
			UserID: cmd.UserID, APIKeyID: cmd.APIKeyID, AccountID: cmd.AccountID,
			RequestID: cmd.RequestID, Model: cmd.Model, InputTokens: cmd.InputTokens,
			SubscriptionID: cmd.SubscriptionID, ActualCost: cmd.BalanceCost + cmd.SubscriptionCost,
		}
	}
	cmds[2].BillingType = service.BillingTypeSubscription
	cmds[2].UsageLog.BillingType = service.BillingTypeSubscription
	// 旧版结算失败后写下的零价行没有账本。不得覆盖或重复收费。
	stale := *cmds[0].UsageLog
	stale.ActualCost = 0
	inserted, err := NewUsageLogRepository(client, integrationDB).Create(ctx, &stale)
	require.NoError(t, err)
	require.True(t, inserted)
	before := readBatchBillingState(t, ctx, f)
	_, err = repo.Apply(ctx, cmds[0])
	require.ErrorIs(t, err, service.ErrUsageBillingRequestConflict)
	require.Equal(t, before, readBatchBillingState(t, ctx, f))

	outcomes, err := repo.ApplyBatch(ctx, cmds)
	require.NoError(t, err)
	require.ErrorIs(t, outcomes[0].Err, service.ErrUsageBillingRequestConflict)
	for _, outcome := range outcomes[1:] {
		require.NoError(t, outcome.Err)
		require.True(t, outcome.Result.Applied)
	}
	after := readBatchBillingState(t, ctx, f)
	require.Equal(t, 3, after.dedupRows)
	require.Equal(t, "9.99992187", after.balance)
	require.Equal(t, "0.00007813", after.keyAUsed)
	require.Equal(t, "1.5000000000", after.subDaily)
	for i, wantCost := range []float64{0, 0.00007813, 1.5, 0} {
		var actual float64
		var tokens int
		var settled bool
		require.NoError(t, integrationDB.QueryRowContext(ctx, `
			SELECT actual_cost, input_tokens, d.id IS NOT NULL
			FROM usage_logs l LEFT JOIN usage_billing_dedup d USING (request_id, api_key_id)
			WHERE l.request_id = $1 AND l.api_key_id = $2`, cmds[i].RequestID, f.keyA).Scan(&actual, &tokens, &settled))
		require.Equal(t, wantCost, actual)
		require.Equal(t, 25, tokens)
		require.Equal(t, i != 0, settled)
	}

	cmds[1].RequestFingerprint = "conflicting-replay"
	outcomes, err = repo.ApplyBatch(ctx, cmds[1:])
	require.NoError(t, err)
	require.ErrorIs(t, outcomes[0].Err, service.ErrUsageBillingRequestConflict)
	for _, outcome := range outcomes[1:] {
		require.NoError(t, outcome.Err)
		require.False(t, outcome.Result.Applied)
	}
	require.Equal(t, after, readBatchBillingState(t, ctx, f))
}

func TestUsageBillingAtomicBatch_RollsBackOnSettlementFailure(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	f := newBatchBillingFixture(t, client, 10)
	before := readBatchBillingState(t, ctx, f)
	cmds := f.commands(uuid.NewString(), []batchBillingStep{{balance: 2}, {subscription: 1}})
	for _, cmd := range cmds {
		cmd.UsageLog = &service.UsageLog{
			UserID: cmd.UserID, APIKeyID: cmd.APIKeyID, AccountID: cmd.AccountID,
			RequestID: cmd.RequestID, Model: "gpt-5.1",
		}
	}
	_, err := integrationDB.ExecContext(ctx, "UPDATE user_subscriptions SET deleted_at = now() WHERE id = $1", f.subscriptionID)
	require.NoError(t, err)
	_, err = repo.ApplyBatch(ctx, cmds)
	require.ErrorIs(t, err, service.ErrSubscriptionNotFound)
	require.Equal(t, before, readBatchBillingState(t, ctx, f))
	var count int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM usage_logs WHERE api_key_id = $1", f.keyA).Scan(&count))
	require.Zero(t, count)
}

func TestOpenAIGatewayUsageBilling_ConcurrentReplay(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	f := newBatchBillingFixture(t, client, 10)
	repo := NewUsageBillingRepository(client, integrationDB)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	svc := service.NewOpenAIGatewayService(nil, NewUsageLogRepository(client, integrationDB), repo, nil,
		nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
	requestID := uuid.NewString()
	const n = 8
	results := make(chan error, n)
	for range n {
		go func() {
			results <- svc.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
				Result: &service.OpenAIForwardResult{
					RequestID: requestID, Model: "gpt-5.1",
					Usage: service.OpenAIUsage{InputTokens: 1000, OutputTokens: 200},
				},
				APIKey: &service.APIKey{ID: f.keyA}, User: &service.User{ID: f.userID},
				Account: &service.Account{ID: f.accountP}, SessionID: "one-session",
			})
		}()
	}
	for range n {
		require.NoError(t, <-results)
	}
	var count int
	var charged, amount float64
	var session string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		SELECT COUNT(*), 10 - MIN(u.balance), SUM(l.actual_cost), MIN(l.session_id)
		FROM usage_billing_dedup d JOIN usage_logs l USING (request_id, api_key_id)
		JOIN users u ON u.id = l.user_id WHERE d.api_key_id = $1`, f.keyA).Scan(&count, &charged, &amount, &session))
	require.Equal(t, 1, count)
	require.Positive(t, amount)
	require.Equal(t, charged, amount)
	require.Equal(t, "one-session", session)
}
