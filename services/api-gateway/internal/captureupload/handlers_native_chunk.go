package captureupload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
)

var errChunkTooLarge = errors.New("capture upload chunk exceeds negotiated size")

func (h *Handler) appendLegacyChunk(ctx context.Context, tenantID string, session Session, offset int64, hash string, body io.Reader) (Session, error) {
	data, err := io.ReadAll(body)
	if err != nil || int64(len(data)) > session.ChunkSize {
		return Session{}, errChunkTooLarge
	}
	return h.service.AppendChunk(ctx, tenantID, session.ID, ChunkInput{Offset: offset, SHA256: hash, Data: data})
}

func (h *Handler) stageNativeChunk(ctx context.Context, session Session, offset int64, hash string, body io.Reader) (Session, error) {
	expected := normalizeSHA256(hash)
	if expected == "" {
		return Session{}, ErrHashMismatch
	}
	// 先用限长临时文件校验实际字节，再预留分片。错误的请求摘要不能占住以后重试的同一分片。
	part, err := os.CreateTemp("", "edugrade-capture-part-*")
	if err != nil {
		return Session{}, errors.Join(ErrStorage, err)
	}
	defer func() {
		_ = part.Close()
		_ = os.Remove(part.Name())
	}()
	digest := sha256.New()
	size, err := io.CopyBuffer(io.MultiWriter(part, digest), body, make([]byte, 64*1024))
	var bodyLimit *http.MaxBytesError
	if size > session.ChunkSize || errors.As(err, &bodyLimit) {
		return Session{}, errChunkTooLarge
	}
	if err != nil {
		return Session{}, errors.Join(ErrStorage, err)
	}
	if hex.EncodeToString(digest.Sum(nil)) != expected {
		return Session{}, ErrHashMismatch
	}
	if _, err := part.Seek(0, io.SeekStart); err != nil {
		return Session{}, errors.Join(ErrStorage, err)
	}
	return h.service.AppendStagedNativeChunk(ctx, session, offset, expected, size, part)
}
