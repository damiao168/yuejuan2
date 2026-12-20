package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/score"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"github.com/google/uuid"
)

func TestPostgresAsyncFormalScoreExportRetainsPublishedWorkbook(t *testing.T) {
	database, _, admin, fixture, answers, _ := repairFixture(t)
	objects, bucket := e2ePrivateExportObjectStorage(t)
	router := e2ePostgresRouterWithBucket(database, objects, bucket)
	ctx := t.Context()
	e2eActivatePostgresDemoUsers(t, database, []string{"school_admin", "teacher"})
	e2eBindPostgresSchoolAdmin(t, database, "school_admin", fixture.SchoolID)
	ownerID := e2eLookupUserID(t, database, "demo", "school_admin")
	owner := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	teacherID := e2eLookupUserID(t, database, "demo", "teacher")
	bookmarkExec(t, database, `UPDATE app_user SET school_id=$2::uuid,teaching_subjects=ARRAY[e.subject]
FROM exam e WHERE app_user.id=$1::uuid AND e.id=$3::uuid`, teacherID, fixture.SchoolID, fixture.ExamID)
	teacher := e2eLoginWithTenant(t, router, "demo", "teacher", "ChangeMe123!")

	examPath := "/api/v1/exams/" + fixture.ExamID
	submit := examPath + "/score-release-exports"
	const key = "formal-workbook-first"
	const nextKey = "formal-workbook-next"
	readReceipt := func(response *httptest.ResponseRecorder) exportjob.Receipt {
		t.Helper()
		var result exportjob.Receipt
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Body.Len() >= 1024 || result.ExportID == "" {
			t.Fatalf("invalid export receipt: %.300s", response.Body.String())
		}
		return result
	}
	enqueue := func(token, command string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		return e2eExpectStatus(t, router, http.MethodPost, submit, token, "", expected, map[string]string{idempotency.Header: command})
	}
	read := func(path, token string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		return e2eExpectStatus(t, router, http.MethodGet, path, token, "", expected)
	}

	e2eExpectStatus(t, router, http.MethodPost, submit, owner, "", http.StatusBadRequest)
	enqueue(owner, key, http.StatusConflict)
	publication := e2eExpectStatus(t, router, http.MethodPost, examPath+"/publish", admin, `{"reason":"publish initial workbook fixture"}`, http.StatusOK)
	var original score.PublishResult
	if err := json.Unmarshal(publication.Body.Bytes(), &original); err != nil || original.ScoreRelease == nil || original.ScoreRelease.Version != 1 {
		t.Fatalf("initial publication missing: %s err=%v", publication.Body.String(), err)
	}
	enqueue(teacher, key, http.StatusForbidden)
	first := readReceipt(enqueue(owner, key, http.StatusAccepted))
	if first.Status != "queued" || first.FileID != "" || first.DownloadURL != "" || first.SHA256 != "" || first.RowCount != nil {
		t.Fatalf("new job should return only queued metadata: %#v", first)
	}
	firstStatus := submit + "/" + first.ExportID
	read(firstStatus+"/download", owner, http.StatusConflict)

	// 先提交任务，再通过正式发布移动当前版本。后台首次领取时，原版本已成为历史版本。
	releases := scorerelease.NewService(scorerelease.NewPostgresStore(database, nil))
	question := fixture.QuestionIDs["single_choice"]
	corrected, err := releases.CreateFromRegrade(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, scorerelease.CreateRegradeInput{
		SourceReleaseID: original.ScoreRelease.ID, QuestionID: question, Reason: "change published workbook score", IdempotencyKey: uuid.NewString(),
		Changes: []scorerelease.RegradeChange{{SubmissionID: answers[0].submission, QuestionID: question, Score: 1, MaxScore: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	correctedPath := "/api/v1/score-releases/" + corrected.ID
	preview := e2eGetJSON(t, router, correctedPath+"/student-preview?student_id="+answers[0].student+"&publication_preview=draft", admin, http.StatusOK)
	snapshot := e2eString(t, preview, "publication_snapshot")
	e2eExpectStatus(t, router, http.MethodPost, correctedPath+"/publish", admin,
		story056JSON(t, map[string]string{"publication_snapshot": snapshot}), http.StatusOK)

	replay := readReceipt(enqueue(owner, key, http.StatusAccepted))
	if replay.ExportID != first.ExportID || replay.Status != first.Status {
		t.Fatalf("publication changed the existing command receipt: first=%#v replay=%#v", first, replay)
	}
	jobs := exportjob.NewPostgresStore(database)
	modules := ApplicationModules{FormalScoreExports: &formalScoreExportHandler{
		jobs: jobs, scores: scorerelease.NewPostgresStore(database, nil), audits: auth.NewPostgresStore(database), objects: objects,
	}}
	worker, err := exportjob.NewProcessor(jobs, objects, bucket, t.TempDir(), modules.renderPrivateExport)
	if err != nil {
		t.Fatal(err)
	}
	var studentNo string
	if err := database.QueryRowContext(ctx, `SELECT student_no_snapshot FROM exam_candidate_snapshot
WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND student_id=$3::uuid`,
		fixture.TenantID, fixture.ExamID, answers[0].student).Scan(&studentNo); err != nil {
		t.Fatal(err)
	}

	verifyDownload := func(job exportjob.Receipt, releaseID string, version int, expectedScore string) {
		t.Helper()
		if ran, err := worker.RunOnce(ctx, "formal-workbook-test"); !ran || err != nil {
			t.Fatalf("private export worker ran=%v: %v", ran, err)
		}
		statusPath := submit + "/" + job.ExportID
		ready := readReceipt(read(statusPath, owner, http.StatusOK))
		if ready.ExportID != job.ExportID || ready.Status != "succeeded" || ready.FileID == "" ||
			ready.DownloadURL != statusPath+"/download" || ready.RowCount == nil || *ready.RowCount != int64(len(answers)) {
			t.Fatalf("invalid completed workbook receipt: %#v", ready)
		}
		// 同校教师不能读取整校导出。有管理权的其他操作者也不能读取这个人的私有作业。
		read(statusPath, teacher, http.StatusForbidden)
		read(ready.DownloadURL, teacher, http.StatusForbidden)
		read(statusPath, admin, http.StatusNotFound)
		read(ready.DownloadURL, admin, http.StatusNotFound)
		file := read(ready.DownloadURL, owner, http.StatusOK)
		content := file.Body.Bytes()
		sum := sha256.Sum256(content)
		digest := hex.EncodeToString(sum[:])
		disposition, params, err := mime.ParseMediaType(file.Header().Get("Content-Disposition"))
		if err != nil || disposition != "attachment" || !strings.HasSuffix(params["filename"], ".xlsx") ||
			file.Header().Get("Content-Type") != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" ||
			file.Header().Get("Cache-Control") != "private, no-store" || ready.SHA256 != digest ||
			file.Header().Get("X-EduGrade-Content-SHA256") != digest ||
			file.Header().Get("Content-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(sum[:])+":" {
			t.Fatalf("incorrect workbook download headers or digest: receipt=%#v headers=%v", ready, file.Header())
		}
		assertFormalScoreExportWorkbook(t, content, fixture.ExamID, releaseID, version, studentNo, expectedScore)

		var auditCount int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tenant_id=$1::uuid AND actor_id=$2::uuid
AND action='score_release.formal_exported' AND target_type='exam' AND target_id=$3::uuid
AND after_value->>'exam_id'=$3::uuid::text AND after_value->>'export_id'=$4 AND after_value->>'format'='xlsx'
AND after_value->>'sha256'=$5 AND after_value->>'template_version'='school-teacher-v1' AND after_value->'row_count'=to_jsonb($6::bigint)
AND after_value->'releases' @> jsonb_build_array(jsonb_build_object('exam_id',$3::uuid::text,'release_id',$7::text,'version',$8::int))`,
			fixture.TenantID, ownerID, fixture.ExamID, job.ExportID, digest, *ready.RowCount, releaseID, version).Scan(&auditCount); err != nil || auditCount != 1 {
			t.Fatalf("workbook download audit did not bind the owner, bytes and frozen publication: count=%d err=%v", auditCount, err)
		}
	}
	verifyDownload(first, original.ScoreRelease.ID, 1, "0")
	next := readReceipt(enqueue(owner, nextKey, http.StatusAccepted))
	if next.ExportID == first.ExportID {
		t.Fatalf("new command reused the original export: %#v", next)
	}
	verifyDownload(next, corrected.ID, 2, "1")
	var transportRows int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_record WHERE idempotency_key IN ($1,$2)`, key, nextKey).Scan(&transportRows); err != nil || transportRows != 0 {
		t.Fatalf("formal workbook used the generic response cache: count=%d err=%v", transportRows, err)
	}
	bookmarkExec(t, database, `UPDATE user_role SET deleted_at=clock_timestamp() WHERE user_id=$1::uuid`, ownerID)
	read(firstStatus, owner, http.StatusForbidden)
	read(firstStatus+"/download", owner, http.StatusForbidden)
}

func assertFormalScoreExportWorkbook(t *testing.T, content []byte, examID, releaseID string, version int, studentNo, score string) {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("invalid workbook archive: %v", err)
	}
	decode := func(name string, target any) {
		t.Helper()
		entry, err := archive.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer entry.Close()
		if err := xml.NewDecoder(entry).Decode(target); err != nil {
			t.Fatalf("decode workbook entry %s: %v", name, err)
		}
	}
	var metadata struct {
		Properties []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"lpwstr"`
		} `xml:"property"`
	}
	decode("docProps/custom.xml", &metadata)
	var pins []struct {
		ExamID    string `json:"exam_id"`
		ReleaseID string `json:"release_id"`
		Version   int    `json:"version"`
	}
	for _, property := range metadata.Properties {
		if property.Name == "发布版本" {
			if err := json.Unmarshal([]byte(property.Value), &pins); err != nil {
				t.Fatalf("invalid embedded release metadata: %v", err)
			}
			break
		}
	}
	if len(pins) != 1 || pins[0].ExamID != examID || pins[0].ReleaseID != releaseID || pins[0].Version != version {
		t.Fatalf("workbook release pins = %#v, want exam %s release %s version %d", pins, examID, releaseID, version)
	}
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Text  string `xml:"is>t"`
				Value string `xml:"v"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	decode("xl/worksheets/sheet1.xml", &sheet)
	// 单科夹具的学号与科目分数分别在第一列和第三列，对照实际单元格校验分数随发布版本变动。
	for _, row := range sheet.Rows {
		if len(row.Cells) < 3 || row.Cells[0].Text != studentNo {
			continue
		}
		if row.Cells[2].Value != score {
			t.Fatalf("student %s workbook score = %q, want %q", studentNo, row.Cells[2].Value, score)
		}
		return
	}
	t.Fatalf("student %s missing from downloaded workbook", studentNo)
}
