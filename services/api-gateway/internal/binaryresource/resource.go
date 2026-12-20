package binaryresource

import (
	"context"
	"io"
)

// AuditMode 由完成业务授权的入口选择。零值沿用同步强审计。
type AuditMode uint8

const (
	AuditModeStrongCompliance AuditMode = iota
	// 只有能区分本人看图和管理调阅的入口才可选择访问日志。
	AuditModeAccessLog
)

// Resource 描述已校验的私有对象。Open 延迟打开；图片条件请求和 HEAD 不得读取对象存储。
type Resource struct {
	ContentType      string
	Size             int64
	Disposition      string
	ContentDigest    string
	BodyCacheControl string
	ETag             string
	CacheControl     string
	AllowHead        bool
	Open             func(context.Context) (io.ReadCloser, error)
	OpenErrorMessage string
	// BeforeBody 可在对象打开后提交审计。审计失败时响应不包含对象正文。
	BeforeBody      func(context.Context) error
	AuditMode       AuditMode
	AuditAction     string
	AuditTargetType string
	AuditTargetID   string
	AuditReason     string
}
