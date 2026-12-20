package score

import "context"

func (s *MemoryStore) ExportGradesCSV(_ context.Context, tenantID string, examID string, actorID string) (ExportResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return exportGradesCSV(tenantID, examID, actorID, s.listSubmissionGradesLocked(examID, false))
}
