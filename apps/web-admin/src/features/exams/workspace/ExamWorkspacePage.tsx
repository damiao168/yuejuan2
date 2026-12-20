import type { ReactNode } from "react";
import { ErrorState, LoadingState } from "../../../components/common/PageState";
import { useAuth } from "../../../auth/AuthContext";
import { hasEveryPermission, sessionAuthorizationKey } from "../../../auth/session";
import type { ProductExperience } from "../../../router/experience";
import { useExamWorkspace } from "../../../query/examWorkspace";
import { getUserErrorMessage } from "../../../api/client";
import { ExamWorkspaceLayout } from "./ExamWorkspaceLayout";
import { ExamWorkspaceReadOnlyContext } from "./examWorkspaceMode";

export function ExamWorkspacePage({ examId, section, moduleContent, onNavigate, experience }: Readonly<{
  examId: string;
  section: string;
  experience: ProductExperience;
  moduleContent?: ReactNode;
  onNavigate: (path: string) => void;
}>) {
  const { user } = useAuth();
  const { data, error, isPending, refetch } = useExamWorkspace(examId, sessionAuthorizationKey(user));

  if (!data && isPending) return <LoadingState label="正在加载考试工作区" />;
  // 后台重新授权失败时，缓存投影不能继续挂载小题、答卷或成绩等业务模块。
  if (error) return <ErrorState message={getUserErrorMessage(error, "考试工作区加载失败")} onRetry={() => void refetch()} />;
  if (!data) return null;

  // 归档状态暂时无法确认时，服务端也会标记只读，不能只检查考试状态。
  const readOnly = Boolean(data.read_only) || data.exam_status === "archived";
  return <ExamWorkspaceReadOnlyContext.Provider value={readOnly}>
    <ExamWorkspaceLayout
      data={data}
      section={section}
      moduleContent={moduleContent}
      onNavigate={onNavigate}
      canReadReadiness={hasEveryPermission(user, ["exam:manage"])}
      canManageScores={experience === "admin" && hasEveryPermission(user, ["score:manage", "exam:manage", "submission:manage"])}
      canReadGrading={experience === "admin" && hasEveryPermission(user, ["review:manage"])}
    />
  </ExamWorkspaceReadOnlyContext.Provider>;
}
