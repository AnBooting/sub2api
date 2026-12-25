package config

import "github.com/spf13/viper"

// OpenAIFilesConfig 是 OpenAI Files 中继的默认限制。取值范围与硬上限由 service 层执行，
// 越界的值会被收到范围内。
type OpenAIFilesConfig struct {
	// UploadsEnabled 为 nil 时等于 true。
	UploadsEnabled              *bool `mapstructure:"uploads_enabled"`
	MaxFileBytes                int64 `mapstructure:"max_file_bytes"`
	MaxConcurrentUploads        int64 `mapstructure:"max_concurrent_uploads"`
	MaxConcurrentUploadsPerUser int64 `mapstructure:"max_concurrent_uploads_per_user"`
	MaxActiveFilesPerUser       int64 `mapstructure:"max_active_files_per_user"`
	MaxActiveBytesPerUser       int64 `mapstructure:"max_active_bytes_per_user"`
	DefaultExpiresAfterSeconds  int64 `mapstructure:"default_expires_after_seconds"`
	UploadTimeoutSeconds        int64 `mapstructure:"upload_timeout_seconds"`
	UploadStallTimeoutSeconds   int64 `mapstructure:"upload_stall_timeout_seconds"`
}

func setOpenAIFilesDefaults() {
	viper.SetDefault("gateway.openai_files_enabled", false)
	viper.SetDefault("gateway.openai_files.uploads_enabled", true)
	viper.SetDefault("gateway.openai_files.max_file_bytes", int64(512*1024*1024))
	viper.SetDefault("gateway.openai_files.max_concurrent_uploads", 16)
	viper.SetDefault("gateway.openai_files.max_concurrent_uploads_per_user", 4)
	viper.SetDefault("gateway.openai_files.max_active_files_per_user", 0)
	viper.SetDefault("gateway.openai_files.max_active_bytes_per_user", 0)
	viper.SetDefault("gateway.openai_files.default_expires_after_seconds", 0)
	viper.SetDefault("gateway.openai_files.upload_timeout_seconds", 3600)
	viper.SetDefault("gateway.openai_files.upload_stall_timeout_seconds", 30)
}
