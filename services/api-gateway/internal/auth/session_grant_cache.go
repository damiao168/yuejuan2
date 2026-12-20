package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	sessionGrantCacheTTL      = time.Minute
	sessionGrantCacheTimeout  = 25 * time.Millisecond
	sessionGrantCacheMaxBytes = 64 * 1024
)

type sessionGrantProjection struct {
	TenantID    string          `json:"tenant_id"`
	UserID      string          `json:"user_id"`
	Generation  string          `json:"generation"`
	Snapshot    string          `json:"snapshot"`
	CapturedAt  time.Time       `json:"captured_at"`
	Roles       []string        `json:"roles"`
	Permissions []string        `json:"permissions"`
	DataScope   json.RawMessage `json:"data_scope"`
}

// SessionGrantCache 仅缓存已签名的授权投影。会话状态和命中决定始终由当前数据库语句验证。
type SessionGrantCache struct {
	client  redis.Cmdable
	key     []byte
	observe func(string)
}

func NewRedisSessionGrantCache(client redis.Cmdable, deploymentKey string, observe func(string)) *SessionGrantCache {
	mac := hmac.New(sha256.New, []byte(deploymentKey))
	_, _ = mac.Write([]byte("edugrade/auth/session-grant-cache/v1"))
	return &SessionGrantCache{client: client, key: mac.Sum(nil), observe: observe}
}

func sessionGrantCacheKey(tokenHash string) string {
	return "auth:grants:v1:" + tokenHash
}

func (c *SessionGrantCache) record(outcome string) {
	if c.observe != nil {
		c.observe(outcome)
	}
}

func (c *SessionGrantCache) lookup(ctx context.Context, tokenHash string) (*sessionGrantProjection, string) {
	cacheCtx, cancel := context.WithTimeout(ctx, sessionGrantCacheTimeout)
	defer cancel()
	// 读取最多一个完整信封和一个检测越界字节，避免损坏条目把任意大负载带入网关。
	raw, err := c.client.GetRange(cacheCtx, sessionGrantCacheKey(tokenHash), 0, sessionGrantCacheMaxBytes).Result()
	if err != nil {
		return nil, "read_error"
	}
	if raw == "" {
		return nil, "miss"
	}
	projection := c.decode(tokenHash, raw)
	if projection == nil {
		return nil, "invalid"
	}
	return projection, "stale"
}

func (c *SessionGrantCache) store(ctx context.Context, tokenHash string, projection sessionGrantProjection) {
	raw := c.encode(tokenHash, projection)
	if raw == "" {
		return
	}
	cacheCtx, cancel := context.WithTimeout(ctx, sessionGrantCacheTimeout)
	defer cancel()
	if err := c.client.Set(cacheCtx, sessionGrantCacheKey(tokenHash), raw, sessionGrantCacheTTL).Err(); err != nil {
		c.record("write_error")
	}
}

func (c *SessionGrantCache) sign(tokenHash string, payload []byte) []byte {
	mac := hmac.New(sha256.New, c.key)
	// 签名绑定 Redis 键。即使某个投影仍有效，也不能复制到同账号的另一个会话键下。
	_, _ = mac.Write([]byte(tokenHash))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

func (c *SessionGrantCache) encode(tokenHash string, projection sessionGrantProjection) string {
	payload, err := json.Marshal(projection)
	if err != nil || len(payload)+2*sha256.Size > sessionGrantCacheMaxBytes {
		return ""
	}
	return hex.EncodeToString(c.sign(tokenHash, payload)) + string(payload)
}

func (c *SessionGrantCache) decode(tokenHash, raw string) *sessionGrantProjection {
	const signatureSize = 2 * sha256.Size
	if len(raw) <= signatureSize || len(raw) > sessionGrantCacheMaxBytes {
		return nil
	}
	signature, err := hex.DecodeString(raw[:signatureSize])
	payload := []byte(raw[signatureSize:])
	if err != nil || !hmac.Equal(signature, c.sign(tokenHash, payload)) {
		return nil
	}
	var projection sessionGrantProjection
	if err := json.Unmarshal(payload, &projection); err != nil || projection.CapturedAt.IsZero() ||
		projection.Snapshot == "" || len(projection.Snapshot) > 16384 ||
		len(projection.DataScope) == 0 || projection.DataScope[0] != '{' {
		return nil
	}
	for _, id := range []string{projection.TenantID, projection.UserID, projection.Generation} {
		if _, err := uuid.Parse(id); err != nil {
			return nil
		}
	}
	return &projection
}
