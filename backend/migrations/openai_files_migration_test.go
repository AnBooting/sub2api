package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIFilesMigration(t *testing.T) {
	content, err := FS.ReadFile("268_openai_files.sql")
	require.NoError(t, err)
	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS openai_files (")
	require.Contains(t, sql, "CREATE UNIQUE INDEX IF NOT EXISTS openai_files_upstream_file_id_idx ON openai_files (upstream_file_id)")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS openai_file_uploads (")
	// 级联删除会让旧 id 退化成「未登记」，从而绕过归属校验。
	require.NotContains(t, strings.ToUpper(sql), "REFERENCES ")
	require.NotContains(t, strings.ToUpper(sql), "ON DELETE")
}
