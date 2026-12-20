import { Button, Select } from "antd";
import type { ManagedModelAPIConfig, ModelApplications } from "../../../api/modelApiConfig";
import { capabilityVerified, textVerified } from "../lib/modelConfig";
import styles from "./SchoolModelAssignments.module.css";

type Purpose = "document" | "answer_sheet" | "grading";
type Props = Readonly<{
  configs: ManagedModelAPIConfig[];
  currentDefault?: ManagedModelAPIConfig;
  credentialHintIDs: ReadonlySet<string>;
  applications?: ModelApplications;
  loading: boolean;
  applicationError?: string;
  disabled: boolean;
  chatIDs?: readonly string[];
  chatBusy: boolean;
  toggleChat: (id: string) => Promise<void>;
  isBusy: (id: string) => boolean;
  onConfigure: (config: ManagedModelAPIConfig, type: Purpose) => void;
}>;

const titles = { document: "试卷解析", answer_sheet: "答题卡 OCR", grading: "自动阅卷" };

export function SchoolModelAssignments(props: Props) {
  const { configs, applications, chatIDs, disabled, loading, isBusy } = props;
  const byID = new Map(configs.map(item => [item.id, item]));
  const choices = configs.map(config => {
    const name = config.display_name && config.display_name !== config.model_name
      ? `${config.display_name} · ${config.model_name}` : config.model_name;
    const hint = props.credentialHintIDs.has(config.id) && config.credential_hint ? ` · ${config.credential_hint}` : "";
    const available = config.status === "active" && config.credential_configured;
    return { config, available, label: `${name}${hint}${available ? "" : "（不可用）"}` };
  });

  // 单项选择只打开原有确认表单。显示值以本校服务端保存的用途为准，取消时不产生写入。
  function assignment(type: Purpose) {
    const selection = type === "document" ? applications?.document_selection
      : type === "answer_sheet" ? applications?.answer_sheet_selection : applications?.grading_selection;
    const follows = selection?.mode === "follow_chat";
    const current = follows ? props.currentDefault : selection?.mode === "model" ? byID.get(selection.model_config_id ?? "") : undefined;
    const unavailable = disabled || loading || Boolean(props.applicationError) || !selection?.revision || isBusy(`__${type}__`);
    const options = choices.map(({ config, available, label }) => {
      const eligible = available && (type !== "document" || capabilityVerified(config));
      return {
        value: config.id,
        label: type === "document" && available && !eligible ? `${label}（待检测结构化输出）` : label,
        disabled: !eligible || isBusy(config.id),
      };
    });
    const placeholder = loading ? "读取中" : !selection || props.applicationError ? "用途暂不可用"
      : follows ? "未指定默认模型" : selection.mode === "model" ? "已选模型不可用" : "未配置";
    return <div className={styles.field}>
      <div className={styles.label}>
        <label htmlFor={`school-model-${type}`}>{titles[type]}</label>
        {follows ? <small>跟随默认</small> : null}
        {current ? <Button type="link" size="small" disabled={unavailable || isBusy(current.id)}
          aria-label={`管理${titles[type]}设置`} onClick={() => props.onConfigure(current, type)}>管理</Button> : null}
      </div>
      <Select id={`school-model-${type}`} value={props.applicationError ? undefined : current?.id} loading={loading}
        placeholder={placeholder} disabled={unavailable} options={options} showSearch={{ optionFilterProp: "label" }}
        notFoundContent="请先在模型库添加模型"
        onChange={(id: string) => {
          const config = byID.get(id);
          if (config && !unavailable && options.some(option => option.value === id && !option.disabled)) props.onConfigure(config, type);
        }} />
    </div>;
  }

  return <section className={styles.assignments} aria-label="按用途配置学校模型">
    <div className={styles.field}>
      <div className={styles.label}><label htmlFor="school-model-chat">日常对话</label><small>可多选 · 自动保存</small></div>
      <Select<string[]> id="school-model-chat" mode="multiple" maxTagCount={1} value={chatIDs ? [...chatIDs] : []}
        placeholder={chatIDs ? "未开放" : "暂不可用"} loading={props.chatBusy}
        disabled={disabled || props.chatBusy || !chatIDs} showSearch={{ optionFilterProp: "label" }}
        notFoundContent="请先在模型库添加模型"
        options={choices.map(({ config, available, label }) => ({
          label: available && !textVerified(config) ? `${label}（普通回复未通过）` : label,
          value: config.id,
          // 已开放模型即使后来停用，也要允许管理员撤销原授权。
          disabled: isBusy(config.id) || (!chatIDs?.includes(config.id) && (!available || !textVerified(config))),
        }))}
        onSelect={(id: string) => void props.toggleChat(id)}
        onDeselect={(id: string) => void props.toggleChat(id)} />
    </div>
    {assignment("document")}
    {assignment("answer_sheet")}
    {assignment("grading")}
  </section>;
}
