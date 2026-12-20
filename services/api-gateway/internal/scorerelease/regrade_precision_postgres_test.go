package scorerelease

import "testing"

func TestPostgresRegradeRecoversFractionalHistoricalDraft(t *testing.T) {
	db := formalExportTestDB(t)
	f := seedPublicationScores(t, db, [2]string{"0.50", "0.50"}, [2]string{"0.05", "0.20"})
	ctx := t.Context()
	service := NewService(NewPostgresStore(db, nil))
	base, err := service.Create(ctx, f.tenantID, f.examID, f.actorID, CreateInput{Reason: "initial publication", IdempotencyKey: "initial-fractional"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Publish(ctx, f.tenantID, base.ID, f.actorID); err != nil {
		t.Fatal(err)
	}
	input := CreateRegradeInput{
		SourceReleaseID: base.ID, QuestionID: f.questionIDs[0], Reason: "fractional correction", IdempotencyKey: "old-fractional-key",
		Changes: []RegradeChange{{SubmissionID: f.submissionID, QuestionID: f.questionIDs[0], Score: 0.10, MaxScore: 0.50}},
	}
	first, err := service.CreateFromRegrade(ctx, f.tenantID, f.examID, f.actorID, input)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := service.Get(ctx, f.tenantID, first.ID)
	if err != nil || len(detail.Items) != 1 || detail.Items[0].TotalScore != 0.30 {
		t.Fatalf("草稿应保存精确的 0.30 分：%+v，%v", detail, err)
	}
	// 旧随机键草稿已经落库。按任务键重试应回认原草稿，而不是用浮点累加结果创建新版本。
	input.IdempotencyKey = "regrade-job:stored-fractional-mark"
	recovered, err := service.CreateFromRegrade(ctx, f.tenantID, f.examID, f.actorID, input)
	if err != nil || recovered.ID != first.ID || recovered.Version != first.Version {
		t.Fatalf("任务键没有恢复原草稿：首次 %+v，重试 %+v，%v", first, recovered, err)
	}
	versions, err := service.List(ctx, f.tenantID, f.examID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("复评重试留下多余或缺失版本：%+v，%v", versions, err)
	}
}
