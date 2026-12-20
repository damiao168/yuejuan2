import { Alert, Button } from "antd";
import { ShieldAlert } from "lucide-react";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { useBusinessCommandSession } from "../../query/useBusinessCommandSession";
import { AssuranceCalibrationTab } from "./AssuranceCalibrationTab";
import { AssuranceDisagreementsTab } from "./AssuranceDisagreementsTab";
import { AssuranceEligibilityTab } from "./AssuranceEligibilityTab";
import { AssuranceEvaluationTab } from "./AssuranceEvaluationTab";
import type { AssuranceScope } from "./assuranceQuery";
import type { ScoringAssuranceProps } from "./scoringAssuranceModel";
import { useAssuranceRecords } from "./useAssuranceRecords";
import { useScoringAssuranceWorkspace, type AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

export function ScoringAssuranceWorkspace(props: ScoringAssuranceProps) {
  const { user } = useAuth();
  const session = useBusinessCommandSession();
  if (!props.tenantID.trim() || session.scope !== `${user.tenant}:${user.id}`) return null;
  if (!props.canReadEligibility && !props.canManageEvaluations && !props.canReadDisagreements) {
    return <Alert showIcon type="info" message="当前账号没有评分保障查看权限" description="题型准入、离线评测、校准和人机分歧分别由模型治理与阅卷质量权限控制。" />;
  }
  // 锁屏先卸载表单，恢复登录后重新读取。即使本次仍代管同一学校，也不能复用原授权的草稿。
  const authorization = JSON.stringify([sessionAuthorizationKey(user), props.canReadEligibility, props.canManageEligibility,
    props.canManageEvaluations, props.canReadDisagreements, props.canManageDisagreements]);
  const key = JSON.stringify([authorization, session.generation, props.tenantID, props.initialAxis ?? {}]);
  return <ScoringAssuranceContent key={key} scope={{ authorization, session, tenantID: props.tenantID }} {...props} />;
}

function ScoringAssuranceContent({ scope, ...props }: ScoringAssuranceProps & { scope: AssuranceScope }) {
  const workspace = useScoringAssuranceWorkspace(scope, props);
  return (
    <div className="model-assurance-workspace">
      <Alert
        showIcon
        type="info"
        icon={<ShieldAlert size={17} />}
        message="评分保障不会授予模型最终分数权"
        description="准入策略、离线评测、置信度校准与人机分歧均是可追溯的安全证据。未满足任何一项时，系统必须转入人工流程。"
      />
      {props.canReadEligibility ? <AssuranceEligibilityTab workspace={workspace} initialAxis={props.initialAxis} canManageEligibility={props.canManageEligibility} /> : null}
      {props.canManageEvaluations ? <AssuranceReports workspace={workspace} materialDelivery={props.materialDelivery} onMaterialReceived={props.onMaterialReceived} /> : null}
      {props.canReadDisagreements ? <AssuranceDisagreementsTab workspace={workspace} canManageDisagreements={props.canManageDisagreements} /> : null}
    </div>
  );
}

function AssuranceReports({ workspace, ...delivery }: Pick<ScoringAssuranceProps, "materialDelivery" | "onMaterialReceived"> & { workspace: AssuranceWorkspace }) {
  const records = useAssuranceRecords(workspace);
  if (records.denied) {
    return <Alert showIcon type="error" message="加载评分保障证据失败" description={records.denied}
      action={<Button loading={records.assuranceLoading} onClick={() => void records.loadAssurance()}>重试</Button>} />;
  }
  return (
    <AssuranceEvaluationTab workspace={workspace} records={records} {...delivery}>
      <AssuranceCalibrationTab workspace={workspace} records={records} />
    </AssuranceEvaluationTab>
  );
}
