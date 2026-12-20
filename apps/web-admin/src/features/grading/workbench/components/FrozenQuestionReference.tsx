import { Alert, Tabs } from "antd";
import { DeferredMathMarkdown as MathMarkdown } from "../../../../components/common/DeferredMathMarkdown";
import type { Question } from "../../../../api/papers";
import type { WorkbenchContext } from "../gradingWorkbench.types";
import { examSubjectLabel } from "../../../../constants/examStatus";
import featureStyles from "../teacher-product-ux.module.css";
import { FrozenReferenceImages } from "../../../paper-rubric/FrozenReferenceImages";
import { referenceText } from "../../../shared/referenceText";

function referenceEntries(values: readonly unknown[]) {
  // 参考项没有统一 id；按显示内容生成 key，相同内容用各自的出现次数区分。
  const occurrences = new Map<string, number>();
  return values.map((value) => {
    const text = referenceText(value);
    const occurrence = occurrences.get(text) ?? 0;
    occurrences.set(text, occurrence + 1);
    return { key: `${text}:${occurrence}`, text };
  });
}

function ReferenceList({ values, empty }: Readonly<{ values: readonly unknown[]; empty: string }>) {
  return values.length ? <ol className={featureStyles.referenceList}>{referenceEntries(values).map((entry) => <li key={entry.key}><MathMarkdown>{entry.text}</MathMarkdown></li>)}</ol> : <p className="muted">{empty}</p>;
}

export function QuestionReferenceContent({ question }: Readonly<{ question: Question }>) {
  const answerKey = question.answer_key;
  const tolerance = answerKey?.tolerance;
  const toleranceContent = tolerance !== undefined && tolerance !== null
    ? <div><h4>参考答案允许误差</h4><MathMarkdown>{referenceText(tolerance)}</MathMarkdown></div>
    : null;
  const equivalentAnswers = answerKey?.equivalent_answers;
  const equivalentAnswersContent = equivalentAnswers?.length
    ? <><h4>允许的等价答案</h4><ReferenceList values={equivalentAnswers} empty="无" /></>
    : null;
  return <div className={featureStyles.content}>
    {question.stem ? <MathMarkdown>{question.stem}</MathMarkdown> : <Alert type="warning" showIcon message="本题未保存题干，请联系考试管理员核对。" />}
    {question.options?.length ? <ol className={featureStyles.options}>{referenceEntries(question.options).map((entry) => <li key={entry.key}><MathMarkdown>{entry.text}</MathMarkdown></li>)}</ol> : null}
    <h3>参考答案{answerKey?.answer_version ? ` · ${answerKey.answer_version}` : ""}</h3>
    {answerKey ? <><MathMarkdown>{referenceText(answerKey.standard_answer) || "未保存有效参考答案"}</MathMarkdown>
      {toleranceContent}{equivalentAnswersContent}</> : <p className="muted">本任务没有可用的冻结参考答案，不能据此推断学生答案错误。</p>}
    <h3>参考解答{question.solution?.solution_version ? ` · ${question.solution.solution_version}` : ""}</h3>
    {question.solution?.raw_text ? <MathMarkdown>{question.solution.raw_text}</MathMarkdown> : null}
    {question.solution?.steps?.length ? <><h4>解答步骤</h4><ReferenceList values={question.solution.steps} empty="无" /></> : null}
    {!question.solution?.raw_text && !question.solution?.steps?.length ? <p className="muted">本任务没有可用的参考解答，请按冻结评分细则独立判断。</p> : null}
  </div>;
}

export type FrozenReferenceTab = "question" | "rules";

export function FrozenQuestionReference({ context, activeTab, onTabChange }: Readonly<{
  context: WorkbenchContext;
  activeTab?: FrozenReferenceTab;
  onTabChange?: (tab: FrozenReferenceTab) => void;
}>) {
  const question = context.question;
  if (!question) return null;
  return <section className={`frozen-question-reference ${featureStyles.reference}`} aria-label="本任务题目与完整评分依据">
    <strong>{context.task.exam_name || "本次考试"} · {examSubjectLabel(context.task.subject || context.reviewContext.subject_tool_hints.subject_code || "")} · 第 {context.task.question_no} 题</strong>
    <Tabs size="small" activeKey={activeTab} defaultActiveKey="question" onChange={(tab) => onTabChange?.(tab as FrozenReferenceTab)} items={[
      { key: "question", label: "题目与参考解答", children: <><QuestionReferenceContent question={question} />{question.reference_materials && <FrozenReferenceImages taskId={context.task.id}/>}</> },
      { key: "rules", label: "完整评分依据", children: <div>{question.rubric?.status === "missing" ? <Alert type="warning" showIcon message="本任务的冻结评分细则缺失" description="请联系考试管理员核对历史评分依据。当前题库的细则不会替代本任务的冻结版本。" /> : <p>任务冻结细则：{question.rubric?.version || "未记录版本"}；此处只供核对，给分请在最终评分区操作。</p>}
        <h3>评分点</h3><ReferenceList values={question.rubric?.points ?? []} empty="本题没有评分点" />
        <h3>扣分与例外规则</h3><ReferenceList values={question.rubric?.deductions ?? []} empty="冻结细则未提供扣分或例外规则" />
        <h3>评分样例</h3><ReferenceList values={question.rubric?.examples ?? []} empty="冻结细则未提供评分样例" /></div> }
    ]} />
  </section>;
}
