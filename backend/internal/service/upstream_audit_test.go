package service

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

func TestUpstreamAudit(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	defer client.Close()
	snapshot := `{"status":"ok","fresh_until":"2099-01-01T00:00:00Z","data":{"resolved_rate_multiplier":0.25,"effective_rate_multiplier":0.5}}`
	rows := sqlmock.NewRows([]string{"total", "id", "name", "platform", "rate", "groups", "probe", "purchase", "sale", "samples"}).
		AddRow(14, 5, "Alpha", "openai", 0.3, `["Team"]`, snapshot, 0.0, 42.5, `[{"base":10,"rate":0.2,"charged":5,"request_id":"req-1"}]`).
		AddRow(14, 6, "Beta", "openai", 0, `[]`, `{"status":"ok","fresh_until":"2000-01-01T00:00:00Z","data":{"resolved_rate_multiplier":1}}`, nil, 42.5, `[]`).
		AddRow(14, 7, "Gamma", "openai", 1, `[]`, `{"status":"failed","fresh_until":"2099-01-01T00:00:00Z","data":{"resolved_rate_multiplier":1}}`, nil, 42.5, `[]`)
	mock.ExpectQuery("WITH page AS").WithArgs("Team", 12, 12).WillReturnRows(rows)
	svc := NewUsageService(nil, nil, client, nil)
	accounts, total, err := svc.UpstreamAudit(context.Background(), "Team", 2, 12, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 14, total)
	require.Len(t, accounts, 3)
	require.Equal(t, []string{"Team"}, accounts[0].Groups)
	require.Equal(t, 0.25, *accounts[0].Declared)
	require.Equal(t, 0.0, *accounts[0].PurchasePrice)
	require.Equal(t, 42.5, *accounts[0].SalePrice)
	require.Nil(t, accounts[1].PurchasePrice)
	require.Equal(t, 0.2, accounts[0].Samples[0].Rate)
	require.Nil(t, accounts[1].Declared)
	require.Nil(t, accounts[2].Declared)
	require.NoError(t, mock.ExpectationsWereMet())
}
