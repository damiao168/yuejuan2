import { Button } from "antd";
import { ArrowRight, Cloud, UserRound } from "lucide-react";
import type { OnboardingCheck } from "../../api/onboarding";
import { OnboardingCheckCard } from "./OnboardingCheckCard";

const modes = [
  { key: "external", icon: <Cloud size={17} />, title: "受管模型 API", copy: "按学校数据策略调用已配置的模型" },
  { key: "manual", icon: <UserRound size={17} />, title: "人工阅卷", copy: "不依赖 AI 也可完成阅卷" }
];

export function AISetupCard({ check, onNavigate }: Readonly<{ check: OnboardingCheck; onNavigate: (path: string) => void }>) {
  const currentMode = check.metadata?.mode === "external" ? "external" : "manual";
  return (
    <OnboardingCheckCard check={check} action={<Button onClick={() => onNavigate(check.action_path || "/platform/model-config")}>查看 AI 设置 <ArrowRight size={15} /></Button>}>
      <div className="onboarding-mode-list">
        {modes.map((mode) => <div key={mode.key} className={mode.key === currentMode ? "selected" : ""}>{mode.icon}<span><strong>{mode.title}</strong><small>{mode.copy}</small></span></div>)}
      </div>
    </OnboardingCheckCard>
  );
}
