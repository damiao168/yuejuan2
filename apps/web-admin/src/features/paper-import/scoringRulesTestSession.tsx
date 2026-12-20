import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setBusinessCommandScope } from "../../api/businessCommand";
import { AuthProvider } from "../../auth/AuthContext";
import type { SessionUser } from "../../auth/session";

export const scoringUser: SessionUser = {
  id: "synthetic-teacher", username: "teacher", name: "教师", displayName: "教师", role: "teacher", roles: ["teacher"],
  tenant: "synthetic-school", school: "school", currentExam: "", permissions: ["exam:manage", "file:manage"],
  publicComputer: false, organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school"], gradeIds: [], classIds: [] }
};

export function startScoringTestSession() {
  const client = new QueryClient();
  setBusinessCommandScope(scoringUser.tenant, scoringUser.id);
  function Provider({ children, user = scoringUser }: Readonly<{ children: ReactNode; user?: SessionUser }>) {
    return <QueryClientProvider client={client}>
      <AuthProvider user={user} logout={() => undefined}>{children}</AuthProvider>
    </QueryClientProvider>;
  }
  return { Provider, client, clear: () => { client.clear(); setBusinessCommandScope("", ""); } };
}
