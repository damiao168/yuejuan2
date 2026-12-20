import { EduGradeApi, type OnboardingCheck } from "@edugrade/sdk";
import { apiClient } from "./client";

const api = new EduGradeApi(apiClient);

export type { OnboardingCheck, OnboardingReadiness } from "@edugrade/sdk";

export type OnboardingCheckState = OnboardingCheck["state"];
export type OnboardingSeverity = OnboardingCheck["severity"];

export function getOnboardingReadiness() {
  return api.getOnboardingReadiness();
}
