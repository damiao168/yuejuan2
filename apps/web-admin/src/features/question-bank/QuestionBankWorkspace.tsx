import { useEffect, useState } from "react";
import { QuestionBankInspector, QuestionBankList } from "./QuestionBankPanels";
import type { QuestionBankWorkspaceProps } from "./questionBankWorkspaceTypes";
import featureStyles from "./question-bank.module.css";

export function QuestionBankWorkspace(props: QuestionBankWorkspaceProps) {
  const { item } = props;
  const [mobilePane, setMobilePane] = useState<"list" | "detail">("list");
  const selectedItemId = item?.id;
  // 只随题目身份切换面板；同一题的后台刷新不应把用户从列表重新拉回详情。
  useEffect(() => {
    setMobilePane(selectedItemId ? "detail" : "list");
  }, [selectedItemId]);
  return <div className={`${featureStyles.workspace}${item ? " has-selection" : ""} is-${mobilePane}`}>
    <QuestionBankList {...props} onReselect={() => setMobilePane("detail")} />
    <QuestionBankInspector {...props} onBack={() => setMobilePane("list")} />
  </div>;
}

