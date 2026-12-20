package paper

import (
	"context"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

type ResolvedReferenceImage struct {
	Item ReferenceMaterialItem
	Data []byte
	// StandardExamReference 表示冻结来源及资产归属都适合常规阅卷访问审计。
	StandardExamReference bool
}

// Resolve 只接收已冻结的准确绑定；考试使用权不随原题库个人浏览角色变化，
// 显式撤回或源/page/派生资产隔离仍阻断。读取后再次核验，不能通过同名对象换图。
func (s *ReferenceMaterialsService) Resolve(ctx context.Context, tenant, exam, question string, binding *ReferenceMaterialBinding) (ReferenceMaterials, []ResolvedReferenceImage, error) {
	if binding == nil {
		return ReferenceMaterials{}, nil, nil
	}
	m, err := loadReferenceMaterials(ctx, s.db, tenant, exam, question, binding.ID)
	if err != nil {
		return m, nil, err
	}
	if m.UseState != "active" || m.ContentHash != binding.ContentHash || m.Revision != binding.Revision || m.Mode != binding.Mode || len(m.Items) != binding.ImageCount {
		return m, nil, ErrConflict
	}
	var authorizationActive bool
	if err = s.db.QueryRowContext(ctx, `SELECT reference_authorization_active($1,$2)`, tenant, m.ID).Scan(&authorizationActive); err != nil {
		return m, nil, err
	}
	if !authorizationActive {
		return m, nil, ErrConflict
	}
	out := make([]ResolvedReferenceImage, 0, len(m.Items))
	for _, item := range m.Items {
		standard := isStandardReferenceItem(item)
		for _, ref := range []struct{ id, hash string }{{item.Source.SourceAssetID, item.Source.SourceHash}, {item.Source.PageAssetID, item.Source.SHA256}} {
			a, e := s.assets.Get(ctx, tenant, ref.id)
			if e != nil {
				return m, nil, e
			}
			if a.Lifecycle != files.LifecycleActive || a.DeletedAt != nil || a.HashSHA256 != ref.hash {
				return m, nil, ErrConflict
			}
			standard = standard && isStandardReferenceSourceAsset(a)
		}
		a, e := s.assets.Get(ctx, tenant, item.FileAssetID)
		if e != nil {
			return m, nil, e
		}
		if a.Lifecycle != files.LifecycleActive || a.DeletedAt != nil || a.HashSHA256 != item.SHA256 {
			return m, nil, ErrConflict
		}
		data, e := s.readImage(ctx, a)
		if e != nil {
			return m, nil, e
		}
		out = append(out, ResolvedReferenceImage{
			Item: item, Data: data,
			StandardExamReference: standard && a.OwnerType == "question_reference_crop" && a.SubmissionID == "" && a.StudentID == "",
		})
	}
	latest, err := loadReferenceMaterials(ctx, s.db, tenant, exam, question, m.ID)
	if err != nil {
		return m, nil, err
	}
	if latest.AuthorizationRevision != m.AuthorizationRevision || latest.UseState != "active" {
		return m, nil, ErrConflict
	}
	if err = s.db.QueryRowContext(ctx, `SELECT reference_authorization_active($1,$2)`, tenant, m.ID).Scan(&authorizationActive); err != nil {
		return m, nil, err
	}
	if !authorizationActive {
		return m, nil, ErrConflict
	}
	return m, out, nil
}

func isStandardReferenceItem(item ReferenceMaterialItem) bool {
	if item.Role != "question_diagram" && item.Role != "reference_solution" {
		return false
	}
	switch item.Source.Kind {
	case "import_image", "decoded_page", "question_bank":
		return true
	default:
		return false
	}
}

// 导入文件、解码页和题库附件使用这些归属。未知归属和学生答卷资产继续走强审计，包括 Gold 使用的切图。
func isStandardReferenceSourceAsset(asset files.FileAsset) bool {
	if asset.SubmissionID != "" || asset.StudentID != "" {
		return false
	}
	switch asset.OwnerType {
	case "exam", "exam_paper", "import", "generic":
		return true
	default:
		return false
	}
}
