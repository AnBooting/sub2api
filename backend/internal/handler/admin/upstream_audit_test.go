//go:build unit

package admin

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func auditIdentity(role string, userID int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if userID > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		}
		if role != "" {
			c.Set(string(middleware.ContextKeyUserRole), role)
		}
	}
}

func TestUpstreamAuditHandler(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	defer client.Close()
	h := NewUsageHandler(service.NewUsageService(nil, nil, client, nil), nil, nil, nil)
	r := gin.New()
	r.Use(auditIdentity(service.RoleAdmin, 1))
	r.GET("/admin/usage/upstream-audit", h.UpstreamAudit(&AccountHandler{cfg: &config.Config{RunMode: config.RunModeStandard}}))
	rows := sqlmock.NewRows([]string{"total", "accounts"}).AddRow(24, `[]`)
	mock.ExpectQuery("WITH matched AS").WithArgs("Team", 12, 98*12).WillReturnRows(rows)
	res := httptest.NewRecorder()
	r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/admin/usage/upstream-audit?search=%20Team%20&page=99&page_size=4", nil))
	require.Equal(t, http.StatusOK, res.Code)
	require.Contains(t, res.Header().Get("Cache-Control"), "no-store")
	require.JSONEq(t, `{"code":0,"message":"success","data":{"items":[],"total":24,"page":99,"pages":2,"page_size":12}}`, res.Body.String())

	mock.ExpectQuery("WITH matched AS").WithArgs("", 12, (math.MaxInt/12-1)*12).WillReturnError(errors.New("database unavailable"))
	res = httptest.NewRecorder()
	r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/admin/usage/upstream-audit?page_size=1&page="+strconv.Itoa(math.MaxInt), nil))
	require.Equal(t, http.StatusInternalServerError, res.Code)
	require.NotContains(t, res.Body.String(), "database unavailable")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpstreamAuditAccess(t *testing.T) {
	const path = "/api/v1/admin/usage/upstream-audit"
	standard := &AccountHandler{cfg: &config.Config{RunMode: config.RunModeStandard}}
	for _, tc := range []struct {
		name    string
		account *AccountHandler
		role    string
		userID  int64
	}{
		{"anonymous", standard, "", 0},
		{"role without subject", standard, service.RoleAdmin, 0},
		{"non admin", standard, service.RoleUser, 3},
		{"simple mode", &AccountHandler{cfg: &config.Config{RunMode: config.RunModeSimple}}, service.RoleAdmin, 1},
		{"missing mode", &AccountHandler{cfg: &config.Config{}}, service.RoleAdmin, 1},
		{"missing config", &AccountHandler{}, service.RoleAdmin, 1},
		{"missing handler", nil, service.RoleAdmin, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(auditIdentity(tc.role, tc.userID))
			var h *UsageHandler
			r.GET(path, h.UpstreamAudit(tc.account))
			res := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, path, nil)
			r.ServeHTTP(res, request)
			require.Equal(t, http.StatusForbidden, res.Code)
		})
	}
}
