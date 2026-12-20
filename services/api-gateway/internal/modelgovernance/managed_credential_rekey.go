package modelgovernance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

type ModelCredentialRotation struct {
	Checked int `json:"checked"`
	Pending int `json:"pending"`
	Rotated int `json:"rotated"`
}

// RotateModelCredentialKeys 检查指定租户的凭据。应用时只更换旧密文，每批独立提交，失败后可重跑。
// 运行前须让所有在线写入进程使用同一当前密钥。退役前对所有租户再干跑一次，核对待处理数量为零。
func (s *PostgresStore) RotateModelCredentialKeys(ctx context.Context, tenantID string, batchSize int, apply bool) (ModelCredentialRotation, error) {
	result := ModelCredentialRotation{}
	if s.credentialCipher == nil {
		return result, ErrManagedConfigUnavailable
	}
	tenant, err := uuid.Parse(tenantID)
	if err != nil || tenant == uuid.Nil || batchSize < 1 || batchSize > 500 {
		return result, errors.New("credential rotation requires a tenant UUID and a batch size from 1 to 500")
	}
	var tenantExists bool
	if err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tenant WHERE id=$1::uuid)`, tenant).Scan(&tenantExists); err != nil {
		return result, err
	}
	if !tenantExists {
		return result, ErrNotFound
	}
	var after string
	for {
		last, batch, err := s.rotateModelCredentialBatch(ctx, tenant.String(), after, batchSize, apply)
		if err != nil {
			return result, err
		}
		result.Checked += batch.Checked
		result.Pending += batch.Pending
		result.Rotated += batch.Rotated
		if batch.Checked < batchSize {
			return result, nil
		}
		after = last
	}
}

type sealedModelCredential struct {
	id, keyID         string
	ciphertext, nonce []byte
}

func (s *PostgresStore) rotateModelCredentialBatch(ctx context.Context, tenantID, after string, batchSize int, apply bool) (string, ModelCredentialRotation, error) {
	result := ModelCredentialRotation{}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply})
	if err != nil {
		return "", result, err
	}
	defer tx.Rollback()
	query := `SELECT id::text,encryption_key_id,credential_ciphertext,credential_nonce
FROM managed_model_api_config
WHERE tenant_id=$1::uuid AND (NULLIF($2,'') IS NULL OR id>NULLIF($2,'')::uuid)
  AND ($4 OR encryption_key_id<>$5)
ORDER BY id LIMIT $3`
	if apply {
		// 与模型更新按同一 ID 顺序锁行。读密文和写回处于同一事务，不能覆盖并发更换的模型凭据。
		query += ` FOR UPDATE`
	}
	rows, err := tx.QueryContext(ctx, query, tenantID, after, batchSize, !apply, s.credentialCipher.activeID)
	if err != nil {
		return "", result, err
	}
	defer rows.Close()
	credentials := make([]sealedModelCredential, 0, batchSize)
	for rows.Next() {
		var sealed sealedModelCredential
		if err = rows.Scan(&sealed.id, &sealed.keyID, &sealed.ciphertext, &sealed.nonce); err != nil {
			return "", result, err
		}
		credentials = append(credentials, sealed)
	}
	if err = rows.Err(); err != nil {
		return "", result, err
	}
	if err = rows.Close(); err != nil {
		return "", result, err
	}
	for _, sealed := range credentials {
		plaintext, err := s.credentialCipher.Decrypt(sealed.keyID, sealed.ciphertext, sealed.nonce, tenantID, sealed.id)
		if err != nil {
			return "", ModelCredentialRotation{}, fmt.Errorf("model credential for config %s cannot be decrypted: %w", sealed.id, err)
		}
		after = sealed.id
		result.Checked++
		if sealed.keyID == s.credentialCipher.activeID {
			continue
		}
		if !apply {
			result.Pending++
			continue
		}
		if err = s.reencryptModelCredential(ctx, tx, tenantID, sealed.id, plaintext); err != nil {
			return "", ModelCredentialRotation{}, err
		}
		result.Rotated++
	}
	if err = tx.Commit(); err != nil {
		return "", ModelCredentialRotation{}, err
	}
	return after, result, nil
}

func (s *PostgresStore) reencryptModelCredential(ctx context.Context, tx *sql.Tx, tenantID, id, plaintext string) error {
	ciphertext, nonce, err := s.credentialCipher.Encrypt(plaintext, tenantID, id)
	if err != nil {
		return err
	}
	// 模型连接的明文和探测依据未变，所以保留业务更新时间和既有验证证据。
	updated, err := tx.ExecContext(ctx, `UPDATE managed_model_api_config
SET credential_ciphertext=$3,credential_nonce=$4,encryption_key_id=$5
WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, id, ciphertext, nonce, s.credentialCipher.activeID)
	if err != nil {
		return err
	}
	count, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("model credential rotation did not update config %s", id)
	}
	return nil
}
