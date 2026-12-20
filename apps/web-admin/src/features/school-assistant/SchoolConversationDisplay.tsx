import { useEffect, useState, type CSSProperties, type RefObject, type UIEventHandler, type WheelEventHandler } from "react";
import { Button, Tooltip } from "antd";
import { Bot, Check, ChevronDown, Copy, FileText, MessageSquareText, Plus, RotateCcw, Trash2 } from "lucide-react";
import type { SessionUser } from "../../auth/session";
import type { SchoolChatMessage, SchoolChatModel } from "../../api/schoolAiChat";
import { MathMarkdown } from "../../components/common/MathMarkdown";
import { ConversationEvidenceView } from "./ConversationEvidenceView";
import { canPreviewConversationImage, ConversationImage } from "./ConversationImage";
import type { ConversationEvidence } from "./conversationState";
import type { ConversationThread } from "./conversationStorage";
import type { PendingConversation } from "./conversationPresentation";
import { isPublicWebTool, publicConversationEvidence } from "./conversationWebSearch";
import { hasConversationHistoryExcerpt, pinnedConversationMemorySources } from "./conversationHistory";

interface ReasoningProps {
  content: string;
  defaultExpanded?: boolean;
  onToggle?: (expanded: boolean) => void;
  streaming?: boolean;
}

// 组件在模块级定义，增量刷新不会因组件类型变化重建 Markdown 或展开状态。
function ReasoningDisclosure({ content, defaultExpanded = false, onToggle, streaming = false }: Readonly<ReasoningProps>) {
  const [expanded, setExpanded] = useState(defaultExpanded);
  return <div className={`school-chat-reasoning ${expanded ? "is-expanded" : ""}`}>
    <button type="button" className="school-chat-reasoning-toggle" aria-expanded={expanded} onClick={() => {
      const next = !expanded;
      onToggle?.(next);
      setExpanded(next);
    }}><span>思考过程</span><span className="school-chat-reasoning-control">{expanded ? "收起" : "展开"}<ChevronDown size={14} /></span></button>
    {expanded ? <div className="school-chat-reasoning-content"><MathMarkdown promoteInlineMath={false} streaming={streaming}>{content}</MathMarkdown></div> : null}
  </div>;
}

interface HistoryProps {
  threads: readonly ConversationThread[];
  activeId: string | null;
  pending: Readonly<Record<string, PendingConversation>>;
  onNew: () => void;
  onSelect: (id: string) => void;
  onDelete: (thread: ConversationThread) => void;
}

export function ConversationHistory({ threads, activeId, pending, onNew, onSelect, onDelete }: Readonly<HistoryProps>) {
  return <>
    <div className="school-chat-history-head"><span>对话历史</span></div>
    <Button className="school-chat-new" icon={<Plus size={17} />} onClick={onNew}>开启新对话</Button>
    <div className="school-chat-thread-list">
      {threads.length === 0 ? <p className="school-chat-history-empty">还没有对话记录</p> : threads.map((thread) => <div className={`school-chat-thread ${activeId === thread.id ? "is-active" : ""}`} key={thread.id}>
        <button type="button" onClick={() => onSelect(thread.id)} title={thread.title}><MessageSquareText size={15} /><span>{thread.title}</span>{pending[thread.id] && <i className="school-chat-thread-running" aria-label="回复中" />}</button>
        <Tooltip title="删除对话"><button type="button" className="school-chat-delete" aria-label={`删除对话：${thread.title}`} onClick={() => onDelete(thread)}><Trash2 size={14} /></button></Tooltip>
      </div>)}
    </div>
  </>;
}

function MessageContent({ message }: Readonly<{ message: SchoolChatMessage }>) {
  if (message.role !== "assistant") return message.content;
  if (message.content) return <MathMarkdown promoteInlineMath={false}>{message.content}</MathMarkdown>;
  return <span className="school-chat-interrupted">已中断，尚未生成正文</span>;
}

interface MessagesProps {
  thread: ConversationThread;
  evidence: ReadonlyMap<SchoolChatMessage, ConversationEvidence>;
  user: SessionUser;
  onNavigate?: (path: string) => void;
  reasoningExpanded: boolean;
  copiedMessage: string;
  onCopy: (content: string, key: string) => Promise<void>;
  onReasoningToggle?: (expanded: boolean) => void;
  onToggleMemoryPin?: (sourceID: string) => void;
  memoryPinDisabled?: boolean;
}

export function ConversationMessages({ thread, evidence, user, onNavigate, reasoningExpanded, copiedMessage, onCopy, onReasoningToggle, onToggleMemoryPin, memoryPinDisabled }: Readonly<MessagesProps>) {
  return <>{thread.messages.map((message, index) => {
    const messageKey = `${thread.id}-${index}`;
    return <article className={`school-chat-message is-${message.role}`} key={messageKey}>
      {message.role === "assistant" ? <div className="school-chat-avatar"><Bot size={18} /></div> : null}
      <div className="school-chat-message-body">
        {message.role === "assistant" ? <ConversationEvidenceView evidence={evidence.get(message) ?? publicConversationEvidence(message.web_sources)} user={user} onNavigate={onNavigate} /> : null}
        {message.attachments?.length ? <div className="school-chat-message-files">{message.attachments.map((attachment, attachmentIndex) => canPreviewConversationImage(attachment)
          ? <ConversationImage attachment={attachment} key={`${messageKey}-${attachmentIndex}`} />
          : <span title={attachment.name} key={`${messageKey}-${attachmentIndex}`}><FileText size={14} />{attachment.name}</span>)}</div> : null}
        {message.role === "assistant" && message.reasoning_content ? <ReasoningDisclosure content={message.reasoning_content} defaultExpanded={index === thread.messages.length - 1 && reasoningExpanded} onToggle={index === thread.messages.length - 1 ? onReasoningToggle : undefined} /> : null}
        <MessageContent message={message} />
        {message.role === "user" && message.content && message.memory_source_id && onToggleMemoryPin ? <div className="school-chat-message-actions"><Tooltip title="在本对话中优先保留原文片段，仍受容量限制；联网搜索不使用。取消后不再自动带入这条旧材料。"><Button type="text" size="small" disabled={memoryPinDisabled} aria-pressed={Boolean(message.memory_pinned)} onClick={() => onToggleMemoryPin(message.memory_source_id!)}>{message.memory_pinned ? "取消保留要求" : "保留这条要求"}</Button></Tooltip></div> : null}
        {message.role === "assistant" && message.content ? <div className="school-chat-message-actions"><Button type="text" size="small" icon={copiedMessage === messageKey ? <Check size={14} /> : <Copy size={14} />} onClick={() => void onCopy(message.content, messageKey)}>{copiedMessage === messageKey ? "已复制" : "复制"}</Button></div> : null}
      </div>
    </article>;
  })}</>;
}

const hiddenStatusStyle: CSSProperties = {
  position: "absolute", width: 1, height: 1, padding: 0, margin: -1,
  overflow: "hidden", clipPath: "inset(50%)", whiteSpace: "nowrap", border: 0,
};

interface PendingProps {
  pending: PendingConversation;
  user: SessionUser;
  onReasoningToggle: (expanded: boolean) => void;
}

function pendingConversationStatus(pending: PendingConversation) {
  const thinking = !pending.reasoning && !pending.content;
  const runningWebTool = pending.webSearch ? pending.evidence.tools.find(tool => isPublicWebTool(tool.tool_name) && tool.status === "running") : undefined;
  const searchFinished = pending.evidence.tools.some(tool => isPublicWebTool(tool.tool_name) && tool.status === "completed");
  // 来源要等最终引用核验才返回；搜索已结束时不能因 sources 仍为空而退回“理解问题”。
  const phaseLabels = { understanding: "正在理解问题", searching: "正在搜索公开资料", reading: "正在读取网页", reviewing: "正在核实资料", answering: "正在生成回答" };
  const phaseLabel = pending.evidence.phase ? phaseLabels[pending.evidence.phase] : undefined;
  let label = "思考中";
  if (pending.webSearch) {
    label = searchFinished || pending.evidence.sources.length ? "正在整理回答" : "正在理解问题";
  }
  label = phaseLabel ?? label;
  if (runningWebTool) {
    label = runningWebTool.tool_name === "web_fetch" ? "正在读取网页" : "正在搜索公开资料";
  }
  return { label, searchRunning: Boolean(runningWebTool), waiting: thinking || (Boolean(phaseLabel) && !pending.content) };
}

export function PendingConversationView({ pending, user, onReasoningToggle }: Readonly<PendingProps>) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (pending.content || !pending.startedAt) return;
    // 起点由账户控制器保留，切换栏目后重新打开也不会把长时间等待伪装成刚开始。
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [pending.content, pending.startedAt]);
  const elapsed = pending.startedAt ? Math.max(0, Math.floor((now - pending.startedAt) / 1000)) : 0;
  const { label, searchRunning, waiting } = pendingConversationStatus(pending);
  return <div className="school-chat-waiting"><span className="school-chat-avatar"><Bot size={18} /></span><div className="school-chat-live-body">
    <ConversationEvidenceView evidence={pending.evidence} user={user} allowActions={false} />
    {/* output 只含短状态；富文本和证据沿用外层 flow 的播报边界，不复制到原生状态区域。 */}
    <output className={waiting && !searchRunning ? "school-chat-thinking" : undefined} style={waiting && !searchRunning ? undefined : hiddenStatusStyle}>
      {waiting ? <>{label}<span aria-hidden="true"><i /><i /><i /></span></> : "正在回复"}
    </output>
    {!pending.content && elapsed >= 20 ? <p className="school-chat-interrupted" aria-live="off">已用时 {elapsed} 秒，可停止后重试或切换模型。</p> : null}
    {pending.reasoning ? <ReasoningDisclosure content={pending.reasoning} onToggle={onReasoningToggle} streaming /> : null}
    {pending.content ? <MathMarkdown promoteInlineMath={false} streaming>{pending.content}</MathMarkdown> : null}
  </div></div>;
}

interface FlowProps {
  thread?: ConversationThread;
  pending?: PendingConversation;
  evidence: ReadonlyMap<SchoolChatMessage, ConversationEvidence>;
  failedEvidence?: ConversationEvidence;
  sendError?: string;
  user: SessionUser;
  onNavigate?: (path: string) => void;
  reasoningExpanded: boolean;
  onReasoningToggle: (expanded: boolean) => void;
  copiedMessage: string;
  onCopy: (content: string, key: string) => Promise<void>;
  retryDisabled: boolean;
  onRetry: () => void;
  modelError: string;
  model: SchoolChatModel | null;
  onSuggestion: (question: string) => void;
  scrollRef?: RefObject<HTMLDivElement | null>;
  onScroll?: UIEventHandler<HTMLDivElement>;
  onWheel?: WheelEventHandler<HTMLDivElement>;
  onToggleMemoryPin?: (sourceID: string) => void;
}

export function ConversationFlow({ thread, pending, evidence, failedEvidence, sendError, user, onNavigate, reasoningExpanded, onReasoningToggle, copiedMessage, onCopy, retryDisabled, onRetry, modelError, model, onSuggestion, scrollRef, onScroll, onWheel, onToggleMemoryPin }: Readonly<FlowProps>) {
  const pinnedSources = thread ? pinnedConversationMemorySources(thread) : [];
  return <div ref={scrollRef} className={`school-chat-flow ${!thread ? "is-empty" : ""}`} aria-live="polite" onScroll={onScroll} onWheel={onWheel}>
    {!thread ? <div className="school-chat-welcome">
      <div className="school-chat-welcome-mark"><Bot size={30} strokeWidth={1.6} /></div>
      <h1>有什么可以帮你？</h1>
      <p>直接提问，助手会按需查询学校数据，也可以帮你撰写和分析文字。</p>
      <div className="school-conversation-suggestions" aria-label="建议问题">{["列出我能查看的考试", "这场考试进度怎么样？", "为什么成绩还不能发布？", "帮我起草一份考试通知"].map((question) => <button type="button" key={question} onClick={() => onSuggestion(question)}>{question}</button>)}</div>
      {modelError || (model && !model.available) ? <div className="school-chat-notice" role="alert">{modelError || model?.message}</div> : null}
    </div> : <div className="school-chat-messages">
      {hasConversationHistoryExcerpt(thread) ? <p className="school-chat-interrupted">按相关性带入带来源的用户原文，容量不足时可能省略。联网搜索只承接近期公开问答。</p> : null}
      {(pending?.contextOmitted ?? thread.contextOmitted) ? <p className="school-chat-interrupted" role="status">本次已省略部分旧历史或会话记忆。</p> : null}
      {pinnedSources.length ? <details className="school-chat-memory"><summary>已保留的要求（{pinnedSources.length}）</summary>
        <p>原文只供本对话参考，发送仍受容量限制；联网搜索不使用。</p>
        {pinnedSources.map(source => <div key={source.sourceID}><p style={{ whiteSpace: "pre-wrap" }}>{source.content}</p>
          {onToggleMemoryPin ? <Button type="text" size="small" disabled={Boolean(pending)} onClick={() => onToggleMemoryPin(source.sourceID)}>移除保留要求</Button> : null}</div>)}
      </details> : null}
      <ConversationMessages thread={thread} evidence={evidence} user={user} onNavigate={onNavigate}
        reasoningExpanded={reasoningExpanded} copiedMessage={copiedMessage} onCopy={onCopy} onReasoningToggle={onReasoningToggle} onToggleMemoryPin={onToggleMemoryPin} memoryPinDisabled={Boolean(pending)} />
      {!pending && thread.interruptedReply?.content ? <article className="school-chat-message is-assistant">
        <div className="school-chat-avatar"><Bot size={18} /></div>
        <div className="school-chat-message-body"><p className="school-chat-interrupted">上次未完成的回复</p>
          <MathMarkdown promoteInlineMath={false}>{thread.interruptedReply.content}</MathMarkdown>
        </div>
      </article> : null}
      {pending ? <PendingConversationView pending={pending} user={user} onReasoningToggle={onReasoningToggle} /> : null}
      {sendError ? <div className="school-conversation-failure"><ConversationEvidenceView evidence={failedEvidence} user={user} allowActions={false} /><div className="school-chat-send-error" role="alert"><span>{sendError}</span><Button type="link" size="small" icon={<RotateCcw size={14} />} disabled={retryDisabled} onClick={onRetry}>{thread.interruptedReply ? "重新生成" : "重试"}</Button></div></div> : null}
    </div>}
  </div>;
}
