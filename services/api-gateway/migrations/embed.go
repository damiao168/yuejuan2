// Package migrations 将正式 SQL 和旧库基线指纹随迁移镜像发布。
package migrations

import "embed"

// Files 保留 SQL 文件的原始字节，迁移器用同一份内容执行 SQL 和计算 SHA-256。
//
//go:embed *.sql baseline/000020_fingerprint.sql
var Files embed.FS
