package scorerelease

import (
	"encoding/json"
	"testing"
)

func TestFormalWorkbookSnapshotRequiresUniquePublishedSubjectsAndRequestedExam(t *testing.T) {
	const requestExam = "11111111-1111-4111-8111-111111111111"
	snapshot := FormalWorkbookSnapshot{ExamID: requestExam, SchoolID: "22222222-2222-4222-8222-222222222222",
		Name: "期中考试", School: "学校", Releases: []formalExportPin{
			{ExamID: requestExam, Subject: "mathematics", ReleaseID: "33333333-3333-4333-8333-333333333333", Version: 2},
			{ExamID: "44444444-4444-4444-8444-444444444444", Subject: "english", ReleaseID: "55555555-5555-4555-8555-555555555555", Version: 1},
		}}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var copy FormalWorkbookSnapshot
	if err := json.Unmarshal(data, &copy); err != nil || !copy.ValidFor(requestExam) {
		t.Fatalf("serialized snapshot lost valid publication pins: %+v %v", copy, err)
	}
	if copy.ValidFor(copy.Releases[1].ExamID) {
		t.Fatal("job accepted an unrelated request exam")
	}
	copy.Releases = append(copy.Releases, copy.Releases[0])
	if copy.ValidFor(requestExam) {
		t.Fatal("duplicate exam could pick a different release")
	}
	copy.Releases = copy.Releases[1:2]
	if copy.ValidFor(requestExam) {
		t.Fatal("snapshot omitted the requested exam")
	}
}
