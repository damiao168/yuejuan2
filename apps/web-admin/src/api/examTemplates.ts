import { EduGradeApi } from "@edugrade/sdk";
import { apiClient } from "./client";

export type { ExamTemplateRecord as ExamTemplate, ExamTemplateSection, ExamTemplateSubject } from "@edugrade/sdk";

const examTemplateApi = new EduGradeApi(apiClient);

export function listExamTemplates(filter: { educationStage?: "junior" | "senior" } = {}) {
  return examTemplateApi.listExamTemplates({ query: { education_stage: filter.educationStage } });
}
