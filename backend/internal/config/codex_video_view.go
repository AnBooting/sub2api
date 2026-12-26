package config

import "fmt"

// CodexVideoViewMaxBytes 的默认值与硬上限。硬上限保证 WAV 封装后的 base64 仍低于 Codex 的单段音频限制。
const (
	CodexVideoViewDefaultMaxBytes int64 = 10 << 20
	CodexVideoViewHardMaxBytes    int64 = 46 << 20
	// CodexVideoDirectHardMaxBytes 是直传单个文件的硬上限。
	CodexVideoDirectHardMaxBytes int64 = 512 << 20
)

// CodexVideoViewSettings 是 video_view 的全部负载参数。默认值来自 config.yaml，管理后台保存的值优先，
// 但任何来源都不能越过 CodexVideoViewFields 中的上下限。
type CodexVideoViewSettings struct {
	Enabled                  bool
	InlineMaxBytes           int64
	DirectUploadEnabled      bool
	DirectMaxBytes           int64
	MaxConcurrentPerInstance int64
	MaxConcurrentPerUser     int64
	ResultCacheMaxBytes      int64
	ResultCacheMaxEntries    int64
	ResultCacheTTLSeconds    int64
	FileMappingTTLSeconds    int64
	UploadURLTTLSeconds      int64
	// 以下各项只约束直传。DirectUploadURL 不是参数：它由管理员设置的 API 端点地址得出，为空时不提供直传。
	DirectMaxConcurrentPerInstance int64
	DirectMaxConcurrentPerUser     int64
	DirectMaxBytesPerSecond        int64
	DirectUploadTimeoutSeconds     int64
	DirectStallTimeoutSeconds      int64
	DirectUploadURL                string

	MaxFramesPerView     int64
	MaxFPS               int64
	MaxResolution        int64
	MaxAudioSeconds      int64
	MaxResultPages       int64
	MaxViewsPerRequest   int64
	UploadTimeoutSeconds int64
	ViewTimeoutSeconds   int64
}

// CodexVideoViewField 描述一个参数。Bool 与 Int 恰有一个非空，返回该参数在 settings 中的位置。
type CodexVideoViewField struct {
	Name          string
	About         string
	Unit          string
	Default       int64
	Min, Max      int64
	Unavailable   string // 非空表示暂不可用的原因；该参数只读，且不产生任何效果
	Bool          func(*CodexVideoViewSettings) *bool
	Int           func(*CodexVideoViewSettings) *int64
	fromFlatField bool // 由独立的 config.yaml 键提供，不在 codex_video_view_limits 中
}

// CodexVideoViewFields 是参数名、默认值与上下限的唯一来源，配置校验、管理接口与运行时共用。
var CodexVideoViewFields = []CodexVideoViewField{
	{Name: "enabled", About: "Whole feature. When off, videos already in a conversation are replaced by a short text.",
		fromFlatField: true, Bool: func(s *CodexVideoViewSettings) *bool { return &s.Enabled }},
	{Name: "inline_max_bytes", About: "Largest video file a new call may send. Videos already in a conversation are not affected.",
		Unit: "bytes", Default: CodexVideoViewDefaultMaxBytes, Min: 1, Max: CodexVideoViewHardMaxBytes, fromFlatField: true,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.InlineMaxBytes }},
	{Name: "direct_upload_enabled", About: "Let Codex upload files above inline_max_bytes to this gateway with curl, which streams them to the backend. " +
		"Codex asks its user for approval only when its sandbox has no network access. Requires the API base URL in the site settings.",
		Bool: func(s *CodexVideoViewSettings) *bool { return &s.DirectUploadEnabled }},
	{Name: "direct_max_bytes", About: "Largest file accepted by direct upload.",
		Unit: "bytes", Default: 100 << 20, Min: 1, Max: CodexVideoDirectHardMaxBytes,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.DirectMaxBytes }},
	{Name: "direct_max_concurrent_per_instance", About: "Direct uploads at the same time on each instance.",
		Unit: "uploads", Default: 4, Min: 1, Max: 64,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.DirectMaxConcurrentPerInstance }},
	{Name: "direct_max_concurrent_per_user", About: "The same limit per user on each instance.",
		Unit: "uploads", Default: 2, Min: 1, Max: 64,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.DirectMaxConcurrentPerUser }},
	{Name: "direct_max_bytes_per_second", About: "Bandwidth shared by all direct uploads on each instance, in each direction.",
		Unit: "bytes per second", Default: 50 << 20, Min: 1 << 20, Max: 10 << 30,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.DirectMaxBytesPerSecond }},
	{Name: "direct_upload_timeout_seconds", About: "Time allowed for one direct upload. A slow client can hold an upload slot this long.",
		Unit: "seconds", Default: 1800, Min: 60, Max: 7200,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.DirectUploadTimeoutSeconds }},
	{Name: "direct_stall_timeout_seconds", About: "A direct upload is aborted when waiting for less than 64 KiB from the client takes this long. Time spent waiting for the backend does not count.",
		Unit: "seconds", Default: 30, Min: 5, Max: 300,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.DirectStallTimeoutSeconds }},
	{Name: "max_concurrent_per_instance", About: "Requests exchanging videos with the backend at the same time on each instance.",
		Unit: "steps", Default: 4, Min: 1, Max: 64,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxConcurrentPerInstance }},
	{Name: "max_concurrent_per_user", About: "The same limit per user on each instance.",
		Unit: "steps", Default: 2, Min: 1, Max: 64,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxConcurrentPerUser }},
	{Name: "result_cache_max_bytes", About: "Memory for tool results on each instance.",
		Unit: "bytes", Default: 128 << 20, Min: 1 << 20, Max: 2 << 30,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.ResultCacheMaxBytes }},
	{Name: "result_cache_max_entries", About: "Entries in that cache.",
		Unit: "entries", Default: 512, Min: 1, Max: 16384,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.ResultCacheMaxEntries }},
	{Name: "result_cache_ttl_seconds", About: "How long a tool result is kept in memory.",
		Unit: "seconds", Default: 3600, Min: 60, Max: 86400,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.ResultCacheTTLSeconds }},
	{Name: "file_mapping_ttl_seconds", About: "How long an uploaded file is reused before it is uploaded again.",
		Unit: "seconds", Default: 86400, Min: 60, Max: 30 * 86400,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.FileMappingTTLSeconds }},
	{Name: "upload_url_ttl_seconds", About: "Time in which a one-time direct upload has to start; the user's approval counts towards it.",
		Unit: "seconds", Default: 600, Min: 30, Max: 3600,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.UploadURLTTLSeconds }},
	{Name: "max_frames_per_view", About: "Frames per call. The sampling rate is lowered to fit and the model is told.",
		Unit: "frames", Default: 32, Min: 1, Max: 256,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxFramesPerView }},
	{Name: "max_fps", About: "Highest sampling rate per call.",
		Unit: "frames per second", Default: 30, Min: 1, Max: 60,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxFPS }},
	{Name: "max_resolution", About: "Highest frame height per call.",
		Unit: "pixels", Default: 1080, Min: 16, Max: 2048,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxResolution }},
	{Name: "max_audio_seconds", About: "Longest range for which audio is returned.",
		Unit: "seconds", Default: 600, Min: 1, Max: 7200,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxAudioSeconds }},
	{Name: "max_result_pages", About: "Result pages fetched per call; a page holds at most 12 frames. Audio is fetched separately if the limit cuts it off.",
		Unit: "pages", Default: 8, Min: 1, Max: 32,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxResultPages }},
	{Name: "max_views_per_request", About: "Results fetched from the backend per request; the rest follow with later requests.",
		Unit: "views", Default: 16, Min: 1, Max: 64,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.MaxViewsPerRequest }},
	{Name: "upload_timeout_seconds", About: "Time allowed for sending one file to the backend.",
		Unit: "seconds", Default: 120, Min: 5, Max: 230,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.UploadTimeoutSeconds }},
	{Name: "view_timeout_seconds", About: "Time allowed for one result page.",
		Unit: "seconds", Default: 180, Min: 5, Max: 230,
		Int: func(s *CodexVideoViewSettings) *int64 { return &s.ViewTimeoutSeconds }},
}

// CodexVideoViewFieldByName 按名称查找参数。
func CodexVideoViewFieldByName(name string) (CodexVideoViewField, bool) {
	for _, field := range CodexVideoViewFields {
		if field.Name == name {
			return field, true
		}
	}
	return CodexVideoViewField{}, false
}

// Check 报告数值是否在允许范围内，错误文本包含上下限。
func (f CodexVideoViewField) Check(value int64) error {
	if value < f.Min || value > f.Max {
		return fmt.Errorf("%s must be between %d and %d %s, got %d", f.Name, f.Min, f.Max, f.Unit, value)
	}
	return nil
}

// CodexVideoViewDefaults 返回 config.yaml 给出的默认值；未配置或越界的项使用内置默认值。
func (c *GatewayConfig) CodexVideoViewDefaults() CodexVideoViewSettings {
	var settings CodexVideoViewSettings
	for _, field := range CodexVideoViewFields {
		if field.Int == nil {
			continue
		}
		value := field.Default
		if configured, ok := c.CodexVideoViewLimits[field.Name]; ok && field.Unavailable == "" && field.Check(configured) == nil {
			value = configured
		}
		*field.Int(&settings) = value
	}
	settings.Enabled = c.CodexVideoViewEnabled
	if c.CodexVideoViewMaxBytes > 0 {
		settings.InlineMaxBytes = min(c.CodexVideoViewMaxBytes, CodexVideoViewHardMaxBytes)
	}
	return settings
}

func (c *GatewayConfig) validateCodexVideoView() error {
	if c.CodexVideoViewMaxBytes <= 0 || c.CodexVideoViewMaxBytes > CodexVideoViewHardMaxBytes {
		return fmt.Errorf("gateway.codex_video_view_max_bytes must be between 1 and %d", CodexVideoViewHardMaxBytes)
	}
	for name, value := range c.CodexVideoViewLimits {
		field, ok := CodexVideoViewFieldByName(name)
		if !ok || field.Int == nil || field.fromFlatField {
			return fmt.Errorf("gateway.codex_video_view_limits: unknown key %q", name)
		}
		if field.Unavailable != "" {
			return fmt.Errorf("gateway.codex_video_view_limits.%s: %s", name, field.Unavailable)
		}
		if err := field.Check(value); err != nil {
			return fmt.Errorf("gateway.codex_video_view_limits.%w", err)
		}
	}
	return nil
}
