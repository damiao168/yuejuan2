package scorerelease

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"edugrade-enterprise/services/api-gateway/internal/scoreunit"
	"github.com/google/uuid"
)

type Service struct {
	store          Store
	highScorePaper HighScorePaperManager
	now            func() time.Time
}

func NewService(store Store) *Service {
	return &Service{store: store, now: func() time.Time { return time.Now().UTC() }}
}

func (s *Service) WithHighScorePaper(manager HighScorePaperManager) *Service {
	s.highScorePaper = manager
	return s
}

func (s *Service) Create(ctx context.Context, tenantID, examID, actorID string, input CreateInput) (Release, error) {
	// 申诉以已公开的单题分数为依据；只公开总分时不能开启单题申诉窗口。
	if !validIDs(tenantID, examID, actorID) || !normalizeCreate(&input) ||
		(input.AppealWindow.Enabled && !input.VisibilityPolicy.ShowQuestionScores) ||
		(input.VisibilityPolicy.ShowHighScorePaper && !input.VisibilityPolicy.ShowQuestionScores) {
		return Release{}, ErrInvalidInput
	}
	return s.store.Create(ctx, tenantID, examID, actorID, input)
}

func (s *Service) CreateRollback(ctx context.Context, tenantID, examID, actorID string, input RollbackInput) (Release, error) {
	if !validIDs(tenantID, examID, actorID) || !normalizeRollback(&input) {
		return Release{}, ErrInvalidInput
	}
	return s.store.CreateRollback(ctx, tenantID, examID, actorID, input)
}

// CreateFromRegrade 根据已复核的 A19 计划实例化后续不可变发布。
// 它只将冻结的来源发布事实和显式复核替换项交给存储，绝不读取当前可变成绩。
func (s *Service) CreateFromRegrade(ctx context.Context, tenantID, examID, actorID string, input CreateRegradeInput) (Release, error) {
	if !validIDs(tenantID, examID, actorID) || !normalizeRegrade(&input) {
		return Release{}, ErrInvalidInput
	}
	return s.store.CreateFromRegrade(ctx, tenantID, examID, actorID, input)
}

func (s *Service) List(ctx context.Context, tenantID, examID string) ([]Release, error) {
	if !validIDs(tenantID, examID) {
		return nil, ErrInvalidInput
	}
	return s.store.List(ctx, tenantID, examID)
}

func (s *Service) Get(ctx context.Context, tenantID, id string) (Detail, error) {
	if !validIDs(tenantID, id) {
		return Detail{}, ErrInvalidInput
	}
	return s.store.Get(ctx, tenantID, id)
}

func (s *Service) Diff(ctx context.Context, tenantID, id, baseID string) (Diff, error) {
	if !validIDs(tenantID, id, baseID) || id == baseID {
		return Diff{}, ErrInvalidInput
	}
	return s.store.Diff(ctx, tenantID, id, baseID)
}

func (s *Service) Gate(ctx context.Context, tenantID, examID string) (Gate, error) {
	if !validIDs(tenantID, examID) {
		return Gate{}, ErrInvalidInput
	}
	return s.store.Gate(ctx, tenantID, examID)
}

func (s *Service) Publish(ctx context.Context, tenantID, id, actorID string) (Release, error) {
	return s.publish(ctx, tenantID, id, actorID, nil)
}

func (s *Service) publish(ctx context.Context, tenantID, id, actorID string, guard PublishGuard) (Release, error) {
	if !validIDs(tenantID, id, actorID) {
		return Release{}, ErrInvalidInput
	}
	detail, err := s.store.Get(ctx, tenantID, id)
	if err != nil {
		return Release{}, err
	}
	if detail.Release.Status == StatusPublished {
		return s.store.Publish(ctx, tenantID, id, actorID)
	}
	// 旧草稿或从历史版本复制的草稿也要核对冻结策略；已发布版本的幂等重试保留历史事实。
	if detail.Release.AppealWindow.Enabled && !detail.Release.VisibilityPolicy.ShowQuestionScores {
		return Release{}, ErrInvalidInput
	}
	if detail.Release.VisibilityPolicy.ShowHighScorePaper {
		if s.highScorePaper == nil {
			return Release{}, ErrAnonymousPaperUnavailable
		}
		// 匿名高分卷必须先生成并校验派生资产；生成失败时保留草稿，避免发布后才发现图片不可用。
		if err := s.highScorePaper.Prepare(ctx, tenantID, id, actorID); err != nil {
			return Release{}, err
		}
	}
	if guard != nil {
		publisher, ok := s.store.(guardedPublisher)
		if !ok {
			return Release{}, ErrInvalidInput
		}
		return publisher.PublishGuarded(ctx, tenantID, id, actorID, guard)
	}
	return s.store.Publish(ctx, tenantID, id, actorID)
}

func (s *Service) RevokeHighScorePaper(ctx context.Context, tenantID, id, actorID string) error {
	if !validIDs(tenantID, id, actorID) {
		return ErrInvalidInput
	}
	if s.highScorePaper == nil {
		return ErrAnonymousPaperUnavailable
	}
	return s.highScorePaper.Revoke(ctx, tenantID, id, actorID)
}

func (s *Service) CurrentPublished(ctx context.Context, tenantID, examID string) (Detail, error) {
	if !validIDs(tenantID, examID) {
		return Detail{}, ErrInvalidInput
	}
	return s.store.CurrentPublished(ctx, tenantID, examID)
}

func (s *Service) StudentResult(ctx context.Context, tenantID, examID, studentID string) (StudentResult, error) {
	if !validIDs(tenantID, examID, studentID) {
		return StudentResult{}, ErrInvalidInput
	}
	return s.store.StudentResult(ctx, tenantID, examID, studentID)
}

func (s *Service) StudentQuestion(ctx context.Context, tenantID, examID, studentID, questionID string, expectedReleaseID ...string) (StudentQuestion, error) {
	if !validIDs(tenantID, examID, studentID, questionID) {
		return StudentQuestion{}, ErrInvalidInput
	}
	return s.store.StudentQuestion(ctx, tenantID, examID, studentID, questionID, expectedReleaseID...)
}

func (s *Service) StudentQuestionImage(ctx context.Context, tenantID, examID, studentID, questionID string, expectedReleaseID ...string) (StudentQuestionImageSource, error) {
	if !validIDs(tenantID, examID, studentID, questionID) {
		return StudentQuestionImageSource{}, ErrInvalidInput
	}
	return s.store.StudentQuestionImage(ctx, tenantID, examID, studentID, questionID, expectedReleaseID...)
}

func (s *Service) StudentPaperPageImage(ctx context.Context, tenantID, examID, studentID, questionID string, highScore bool, expectedReleaseID ...string) (StudentQuestionImageSource, error) {
	if !validIDs(tenantID, examID, studentID, questionID) {
		return StudentQuestionImageSource{}, ErrInvalidInput
	}
	return s.store.StudentPaperPageImage(ctx, tenantID, examID, studentID, questionID, highScore, expectedReleaseID...)
}

type selectedHighScorePaperReader interface {
	StudentSelectedHighScorePaperPageImage(context.Context, string, string, string, string, string, string) (StudentQuestionImageSource, error)
}

// StudentSelectedHighScorePaperPageImage 只接受本次匿名集合返回的纸卷标识；不把同学 submission ID 作为公开参数。
// 原图片方法保留旧客户端的首份答卷行为，选择器使用独立方法，避免混入发布版本变参。
func (s *Service) StudentSelectedHighScorePaperPageImage(ctx context.Context, tenantID, examID, studentID, questionID, paperID, expectedReleaseID string) (StudentQuestionImageSource, error) {
	if !validIDs(tenantID, examID, studentID, questionID, paperID) {
		return StudentQuestionImageSource{}, ErrInvalidInput
	}
	parsedPaperID, err := uuid.Parse(paperID)
	if err != nil {
		return StudentQuestionImageSource{}, ErrInvalidInput
	}
	reader, ok := s.store.(selectedHighScorePaperReader)
	if !ok {
		return StudentQuestionImageSource{}, ErrNotFound
	}
	// 将解析器接受的 UUID 格式规范化，避免数据库把同一标识的其他写法当作非法参数。
	return reader.StudentSelectedHighScorePaperPageImage(ctx, tenantID, examID, studentID, questionID, parsedPaperID.String(), expectedReleaseID)
}

// 答案属于公开题目的固定内容；旧字段保留接口兼容，新版本不再接受单独关闭。
// 新建时启用优秀答卷但未提供名次范围则采用 10；历史发布读取不调用本函数，保留单份兼容。
func normalizeReleaseVisibility(policy VisibilityPolicy) VisibilityPolicy {
	policy.ShowAnswers = true
	if !policy.ShowHighScorePaper {
		policy.HighScorePaperTopN = nil
	} else if policy.HighScorePaperTopN == nil {
		policy.HighScorePaperTopN = new(10)
	}
	return policy
}

func normalizeCreate(input *CreateInput) bool {
	if topN := input.VisibilityPolicy.HighScorePaperTopN; topN != nil && (*topN < 1 || *topN > 100) {
		return false
	}
	input.VisibilityPolicy = normalizeReleaseVisibility(input.VisibilityPolicy)
	input.Source = strings.ToLower(strings.TrimSpace(input.Source))
	input.Reason = strings.TrimSpace(input.Reason)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	if input.Source == "" {
		input.Source = SourceInitial
	}
	if !oneOf(input.Source, SourceInitial, SourceRegrade, SourceAppeal, SourceMigration) ||
		input.Reason == "" || utf8.RuneCountInString(input.Reason) > 1000 ||
		utf8.RuneCountInString(input.IdempotencyKey) < 8 || utf8.RuneCountInString(input.IdempotencyKey) > 200 {
		return false
	}
	return normalizeWindow(&input.AppealWindow)
}

func normalizeRollback(input *RollbackInput) bool {
	input.SourceReleaseID = strings.TrimSpace(input.SourceReleaseID)
	input.Reason = strings.TrimSpace(input.Reason)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	return input.SourceReleaseID != "" && input.Reason != "" && utf8.RuneCountInString(input.Reason) <= 1000 &&
		utf8.RuneCountInString(input.IdempotencyKey) >= 8 && utf8.RuneCountInString(input.IdempotencyKey) <= 200
}

func normalizeRegrade(input *CreateRegradeInput) bool {
	input.SourceReleaseID = strings.TrimSpace(input.SourceReleaseID)
	input.QuestionID = strings.TrimSpace(input.QuestionID)
	input.Reason = strings.TrimSpace(input.Reason)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	if input.SourceReleaseID == "" || input.QuestionID == "" || input.Reason == "" ||
		utf8.RuneCountInString(input.Reason) > 1000 || utf8.RuneCountInString(input.IdempotencyKey) < 8 ||
		utf8.RuneCountInString(input.IdempotencyKey) > 200 || len(input.Changes) == 0 {
		return false
	}
	seen := make(map[string]struct{}, len(input.Changes))
	for index := range input.Changes {
		change := &input.Changes[index]
		change.SubmissionID = strings.TrimSpace(change.SubmissionID)
		change.QuestionID = strings.TrimSpace(change.QuestionID)
		change.ReviewedGradeID = strings.TrimSpace(change.ReviewedGradeID)
		// 复评发布只接收已入库的复核事实，分数应已符合成绩列的百分位精度。
		score, scoreOK := scoreunit.FromStored(change.Score)
		maximum, maxOK := scoreunit.FromStored(change.MaxScore)
		if change.SubmissionID == "" || change.QuestionID != input.QuestionID || !scoreOK || !maxOK || score > maximum {
			return false
		}
		key := change.SubmissionID + "\x00" + change.QuestionID
		if _, exists := seen[key]; exists {
			return false
		}
		seen[key] = struct{}{}
	}
	return true
}

func normalizeWindow(window *AppealWindow) bool {
	if !window.Enabled {
		window.OpensAt, window.ClosesAt, window.AllowedReasonCodes = nil, nil, nil
		return true
	}
	if window.ClosesAt != nil && window.OpensAt != nil && !window.ClosesAt.After(*window.OpensAt) {
		return false
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(window.AllowedReasonCodes))
	for _, code := range window.AllowedReasonCodes {
		code = strings.ToLower(strings.TrimSpace(code))
		if code == "" || utf8.RuneCountInString(code) > 64 || seen[code] {
			return false
		}
		seen[code] = true
		clean = append(clean, code)
	}
	sort.Strings(clean)
	window.AllowedReasonCodes = clean
	return true
}

func validIDs(values ...string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return false
		}
	}
	return true
}

func oneOf(value string, values ...string) bool {
	for _, candidate := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

// 申诉窗口包含开始时刻、不包含结束时刻；未设置的端点不限制该方向的时间。
func appealView(window AppealWindow, now time.Time) StudentAppealView {
	view := StudentAppealView{State: "disabled"}
	if !window.Enabled {
		return view
	}
	view.OpensAt, view.ClosesAt = cloneTime(window.OpensAt), cloneTime(window.ClosesAt)
	if window.OpensAt != nil && now.Before(*window.OpensAt) {
		view.State = "upcoming"
		return view
	}
	if window.ClosesAt != nil && !now.Before(*window.ClosesAt) {
		view.State = "closed"
		return view
	}
	view.Open = true
	view.State = "open"
	view.ClosesAt = cloneTime(window.ClosesAt)
	view.AllowedReasonCodes = append([]string(nil), window.AllowedReasonCodes...)
	return view
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := value.UTC()
	return &copy
}
