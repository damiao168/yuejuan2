import { Alert, Button, Drawer, Form, Input, Select } from "antd";
import { DisagreementTaskSelector } from "./DisagreementTaskSelector";
import { taxonomyOptions } from "./scoringAssuranceModel";
import { DisagreementQueue } from "./ScoringAssuranceViews";
import { useAssuranceDisagreements } from "./useAssuranceDisagreements";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

export function AssuranceDisagreementsTab({ workspace, canManageDisagreements }: Readonly<{ workspace: AssuranceWorkspace; canManageDisagreements: boolean }>) {
  const { tenantID, actioning, draft, closeDraft } = workspace;
  const { disagreements, disagreementLoading, disagreementError, severeCount, selectedDisagreement, routeTask, setRouteTask,
    classificationForm, routeForm, onClassify, onRoute, loadDisagreements, submitClassification, submitRoute } =
    useAssuranceDisagreements(workspace, canManageDisagreements);
  const routeDrawerOpen = draft?.kind === "route";

  return (
    <>
      <DisagreementQueue disagreements={disagreements} severeCount={severeCount} disagreementLoading={disagreementLoading}
        disagreementError={disagreementError} canManageDisagreements={canManageDisagreements} taxonomyOptions={taxonomyOptions}
        loadDisagreements={loadDisagreements} onClassify={onClassify} onRoute={onRoute} />

      <Drawer title="人工分类人机分歧" width={520} open={draft?.kind === "classification"} onClose={closeDraft} extra={<Button type="primary" loading={actioning} onClick={() => void submitClassification()}>保存分类</Button>}>
        <Alert showIcon type="info" message="分类仅记录诊断结论" description="不会自动更改学生成绩、重试 AI 或认定任何一方责任。" />
        <Form form={classificationForm} layout="vertical" style={{ marginTop: 16 }}><Form.Item name="taxonomy" label="根因分类" rules={[{ required: true }]}><Select options={taxonomyOptions} /></Form.Item><Form.Item name="notes" label="内部说明（可选）"><Input.TextArea rows={5} maxLength={2000} /></Form.Item></Form>
      </Drawer>

      <Drawer title="关联人工阅卷任务" width={520} open={routeDrawerOpen} onClose={closeDraft} extra={<Button type="primary" loading={actioning} disabled={!routeTask} onClick={() => void submitRoute()}>关联任务</Button>}>
        <Alert showIcon type="warning" message="只能关联现有人工任务" description="该操作不会新建任务、不会直接重评，也不会修改最终成绩。需要更正时请进入正式重评流程。" />
        <Form form={routeForm} layout="vertical" style={{ marginTop: 16 }}><Form.Item name="review_task_id" hidden rules={[{ required: true }]}><Input /></Form.Item></Form>
        {routeDrawerOpen && selectedDisagreement ? <DisagreementTaskSelector key={`${tenantID}:${selectedDisagreement.id}`} tenantID={tenantID} disagreement={selectedDisagreement} disabled={actioning} onSelect={task => { setRouteTask(task); routeForm.setFieldsValue({ review_task_id: task?.id }); }} /> : null}
      </Drawer>
    </>
  );
}
