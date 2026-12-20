package auth

import (
	"context"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

type memoryWechatBinding struct{ TenantID, UserID, Revision string }

// BindWechatIdentity 支持本地部署和测试。生产绑定由管理员验证账户所有者后，在 wechat_identity 中配置。
func (s *MemoryStore) BindWechatIdentity(appID, tenantCode, unionID, openID, userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, user := range s.users {
		if user.TenantCode != tenantCode || user.ID != userID {
			continue
		}
		binding := memoryWechatBinding{user.TenantID, user.ID, uuid.NewString()}
		// 两个标识指向同一份绑定。任一标识改绑时，原账号的另一条索引也必须失效。
		prefix := appID + "|" + tenantCode + "|"
		oldUnion := s.wechatIdentities[prefix+"union|"+unionID].Revision
		oldOpen := s.wechatIdentities[prefix+"open|"+openID].Revision
		for key, prior := range s.wechatIdentities {
			if strings.HasPrefix(key, prefix) && prior.TenantID == user.TenantID &&
				(prior.UserID == user.ID || prior.Revision == oldUnion || prior.Revision == oldOpen) {
				delete(s.wechatIdentities, key)
			}
		}
		if unionID != "" {
			s.wechatIdentities[appID+"|"+tenantCode+"|union|"+unionID] = binding
		}
		if openID != "" {
			s.wechatIdentities[appID+"|"+tenantCode+"|open|"+openID] = binding
		}
	}
}

func (s *MemoryStore) CreateWechatLoginChallenge(ctx context.Context, input CreateWechatLoginChallengeInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, bound := db.TenantFromContext(ctx); bound || input.PollTokenHash == input.StateHash {
		return ErrInvalidCredentials
	}
	if _, exists := s.wechatChallenges[input.ID]; exists {
		return ErrInvalidCredentials
	}
	s.wechatChallenges[input.ID] = WechatLoginChallenge{
		ID: input.ID, StateHash: input.StateHash, PollTokenHash: input.PollTokenHash,
		TenantCode: input.TenantCode, Status: "pending", RememberDevice: input.RememberDevice,
		PublicDevice: input.PublicDevice, ExpiresAt: input.ExpiresAt,
	}
	return nil
}

func (s *MemoryStore) FindWechatLoginChallengeByState(ctx context.Context, stateHash string, now time.Time) (WechatLoginChallenge, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, bound := db.TenantFromContext(ctx); bound {
		return WechatLoginChallenge{}, ErrInvalidCredentials
	}
	for _, challenge := range s.wechatChallenges {
		if challenge.StateHash == stateHash && challenge.Status == "pending" && challenge.ExpiresAt.After(now) && challenge.ConsumedAt.IsZero() {
			return WechatLoginChallenge{ID: challenge.ID, Status: challenge.Status, TenantCode: challenge.TenantCode}, nil
		}
	}
	return WechatLoginChallenge{}, ErrInvalidCredentials
}

func (s *MemoryStore) FindWechatLoginChallenge(ctx context.Context, id, pollTokenHash string, now time.Time) (WechatLoginChallenge, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	challenge, ok := s.wechatChallenges[id]
	if tenantID, bound := db.TenantFromContext(ctx); !ok || challenge.PollTokenHash != pollTokenHash || (bound && tenantID != challenge.TenantID) {
		return WechatLoginChallenge{}, ErrInvalidCredentials
	}
	if !challenge.ExpiresAt.After(now) && challenge.Status == "pending" {
		challenge.Status = "expired"
	}
	result := WechatLoginChallenge{ID: id, Status: challenge.Status, ErrorCode: challenge.ErrorCode, ExpiresAt: challenge.ExpiresAt}
	if challenge.Status == "authorized" {
		result.TenantID, result.UserID = challenge.TenantID, challenge.UserID
	}
	return result, nil
}

func (s *MemoryStore) FindUserByWechatIdentity(_ context.Context, tenantCode, appID, unionID, openID string) (UserWithPassword, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var binding memoryWechatBinding
	var ok bool
	if unionID != "" {
		binding, ok = s.wechatIdentities[appID+"|"+tenantCode+"|union|"+unionID]
	}
	if !ok && openID != "" {
		binding, ok = s.wechatIdentities[appID+"|"+tenantCode+"|open|"+openID]
	}
	if !ok {
		return UserWithPassword{}, ErrWechatIdentityUnbound
	}
	for _, user := range s.users {
		if user.TenantID == binding.TenantID && user.ID == binding.UserID && user.Status == "active" {
			return user, nil
		}
	}
	return UserWithPassword{}, ErrWechatIdentityUnbound
}

func (s *MemoryStore) AuthorizeWechatLoginChallenge(ctx context.Context, input AuthorizeWechatLoginChallengeInput, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.wechatChallenges[input.ID]
	tenantID, bound := db.TenantFromContext(ctx)
	if !ok || !bound || tenantID != input.TenantID || challenge.StateHash != input.StateHash ||
		challenge.Status != "pending" || !challenge.ExpiresAt.After(now) {
		return ErrInvalidCredentials
	}
	// 换码后绑定可能改变。锁内再次核对，两个标识命中不同账号时拒绝授权。
	prefix := input.AppID + "|" + challenge.TenantCode + "|"
	union, hasUnion := s.wechatIdentities[prefix+"union|"+input.UnionID]
	open, hasOpen := s.wechatIdentities[prefix+"open|"+input.OpenID]
	if (!hasUnion && !hasOpen) || (hasUnion && (union.TenantID != tenantID || union.UserID != input.UserID)) ||
		(hasOpen && (open.TenantID != tenantID || open.UserID != input.UserID)) {
		return ErrInvalidCredentials
	}
	if hasOpen && hasUnion && open.Revision != union.Revision {
		return ErrInvalidCredentials
	}
	challenge.authorizedBinding = open.Revision
	if hasUnion {
		challenge.authorizedBinding = union.Revision
	}
	for _, user := range s.users {
		if user.ID == input.UserID && user.TenantID == tenantID && user.Status == "active" {
			challenge.authorizedEpoch = user.SecurityEpoch
			break
		}
	}
	if challenge.authorizedEpoch <= 0 || challenge.authorizedBinding == "" {
		return ErrInvalidCredentials
	}
	challenge.Status, challenge.TenantID, challenge.UserID, challenge.AuthorizedAt = "authorized", tenantID, input.UserID, now
	s.wechatChallenges[input.ID] = challenge
	return nil
}

func (s *MemoryStore) FailWechatLoginChallenge(ctx context.Context, id, stateHash, code string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.wechatChallenges[id]
	if _, bound := db.TenantFromContext(ctx); bound || !ok || challenge.StateHash != stateHash ||
		challenge.Status != "pending" || !challenge.ExpiresAt.After(now) {
		return ErrInvalidCredentials
	}
	challenge.Status, challenge.ErrorCode = "failed", code
	s.wechatChallenges[id] = challenge
	return nil
}

func (s *MemoryStore) ConsumeWechatLoginChallenge(ctx context.Context, id, pollTokenHash string, now time.Time) (WechatLoginChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.wechatChallenges[id]
	tenantID, bound := db.TenantFromContext(ctx)
	if !ok || !bound || challenge.TenantID != tenantID || challenge.PollTokenHash != pollTokenHash ||
		challenge.Status != "authorized" || !challenge.ExpiresAt.After(now) {
		return WechatLoginChallenge{}, ErrInvalidCredentials
	}
	challenge.Status, challenge.ConsumedAt = "consumed", now
	s.wechatChallenges[id] = challenge
	if !s.hasWechatBindingLocked(tenantID, challenge.UserID, challenge.authorizedBinding) {
		return WechatLoginChallenge{}, ErrWechatIdentityUnbound
	}
	valid := false
	for _, user := range s.users {
		if user.ID == challenge.UserID && user.TenantID == tenantID && user.Status == "active" && user.SecurityEpoch == challenge.authorizedEpoch {
			valid = true
			break
		}
	}
	if !valid {
		return WechatLoginChallenge{}, ErrWechatIdentityUnbound
	}
	challenge.StateHash, challenge.PollTokenHash = "", ""
	return challenge, nil
}

// 调用者持有 s.mu，判断和签发不能被重新绑定打断。
func (s *MemoryStore) hasWechatBindingLocked(tenantID, userID, revision string) bool {
	for _, binding := range s.wechatIdentities {
		if binding.TenantID == tenantID && binding.UserID == userID && binding.Revision == revision && revision != "" {
			return true
		}
	}
	return false
}
