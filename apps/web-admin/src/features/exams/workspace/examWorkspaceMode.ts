import { createContext, useContext } from "react";

// 只有工作台成功读取当前授权范围的投影后，业务分区才能获得可写状态。
export const ExamWorkspaceReadOnlyContext = createContext(true);

export function useExamWorkspaceReadOnly() {
  return useContext(ExamWorkspaceReadOnlyContext);
}
