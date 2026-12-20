import { useQuery } from "@tanstack/react-query";
import { getOnboardingReadiness } from "../../api/onboarding";
import { onboardingQueryKey } from "../shared/onboardingQueryKey";

export function useOnboardingReadiness(enabled = true) {
  return useQuery({
    queryKey: onboardingQueryKey,
    queryFn: getOnboardingReadiness,
    enabled,
    staleTime: 15_000,
    retry: 1
  });
}
