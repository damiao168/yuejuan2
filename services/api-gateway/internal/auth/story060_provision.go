package auth

import (
	"context"
	"errors"
)

var ErrStory060ProvisioningInput = errors.New("invalid STORY-060 provisioning input")

type Story060ProvisionStore interface {
	ProvisionStory060SchoolAdmin(ctx context.Context, username, displayName, passwordHash string) error
}

// ProvisionStory060SchoolAdmin 为隔离 STORY-060 数据库写入浏览器测试的合成账号。
func ProvisionStory060SchoolAdmin(ctx context.Context, store Story060ProvisionStore, password string) error {
	if !PasswordMeetsMinimum(password, AdministratorPasswordMinimum) {
		return ErrStory060ProvisioningInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return store.ProvisionStory060SchoolAdmin(ctx, "story060_school_admin", "STORY-060 E2E School Admin", hash)
}
