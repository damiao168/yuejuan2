const referenceLabels: Record<string, string> = {
  stem: "题干",
  description: "说明", label: "说明", rule: "规则", reason: "依据", score: "分值", max_score: "满分",
  answer: "答案", answers: "答案", standard_answer: "参考答案", equivalent_answers: "等价答案",
  text: "内容", raw_text: "内容", solution: "解法", expected: "标准", condition: "条件", conditions: "条件",
  deduction: "扣分", points: "评分点", comment: "评语", title: "标题", note: "备注", examples: "样例",
  required: "必需点", trigger: "触发条件", penalty: "扣分", cap: "上限", max_deduction: "最多扣分", value: "内容",
  criterion: "判定依据", criteria: "判定依据", content: "内容", expression: "表达式", formula: "公式", explanation: "解释", result: "结果", steps: "步骤"
};

/** 资料可能是文本或结构化答案；逐字段保留可读内容，不能用 String(object) 隐掉答案。 */
export function referenceText(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string" || typeof value === "number") return String(value);
  if (typeof value === "boolean") return value ? "是" : "否";
  if (Array.isArray(value)) return value.map(referenceText).filter(Boolean).join("\n\n");
  if (typeof value === "object") return Object.entries(value).filter(([key]) => !["id", "point_id", "rubric_point_id", "source_refs"].includes(key))
    .map(([key, item]) => { const text = referenceText(item); return text ? `${referenceLabels[key] ?? key}：${text}` : ""; }).filter(Boolean).join("\n\n");
  return "";
}
