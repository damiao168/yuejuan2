package files

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PresignDownload 用文件记录中的桶和对象键签发 GET，仅允许走现有可信 MinIO HTTPS 端点。
func (s *MinIOObjectStorage) PresignDownload(ctx context.Context, bucket, key string, deadline time.Time) (string, time.Time, error) {
	if !s.privateHTTPS() {
		return "", time.Time{}, errDownloadTicketUnavailable
	}
	params := url.Values{"response-cache-control": {workerFileCacheControl}}
	signed, expires, err := s.presignObjectURL(deadline, func(ttl time.Duration) (*url.URL, error) {
		return s.client.PresignedGetObject(ctx, bucket, key, ttl, params)
	})
	if errors.Is(err, errObjectTicketWindowElapsed) {
		err = errDownloadTicketUnavailable
	}
	return signed, expires, err
}

var errObjectTicketWindowElapsed = errors.New("object ticket validity window elapsed")

func (s *MinIOObjectStorage) privateHTTPS() bool {
	return s.trustedResponse && s.client.EndpointURL().Scheme == "https"
}

func (s *MinIOObjectStorage) presignObjectURL(deadline time.Time, sign func(time.Duration) (*url.URL, error)) (string, time.Time, error) {
	endpoint := s.client.EndpointURL()
	// SDK 首次签名前可能查询桶区域。若签名跨秒超出截止时间，用已取得的区域信息再签一次。
	for range 2 {
		seconds := deadline.Unix() - time.Now().Unix()
		if seconds < 1 {
			break
		}
		signed, err := sign(time.Duration(seconds) * time.Second)
		if err != nil {
			return "", time.Time{}, ErrStorageFailure
		}
		if signed.Scheme != "https" || !strings.EqualFold(signed.Host, endpoint.Host) {
			return "", time.Time{}, ErrStorageFailure
		}
		query := signed.Query()
		signedAt, parseErr := time.Parse("20060102T150405Z", query.Get("X-Amz-Date"))
		if parseErr != nil || query.Get("X-Amz-Expires") != strconv.FormatInt(seconds, 10) {
			return "", time.Time{}, ErrStorageFailure
		}
		expiresAt := signedAt.Add(time.Duration(seconds) * time.Second)
		if !expiresAt.After(deadline) {
			return signed.String(), expiresAt, nil
		}
	}
	return "", time.Time{}, errObjectTicketWindowElapsed
}
