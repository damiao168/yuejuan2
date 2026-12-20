import styles from "./math-markdown.module.css";

export function MarkdownSourceFallback({ source, className, failed = false }: Readonly<{ source: string; className: string; failed?: boolean }>) {
  return <div className={`math-markdown ${styles.markdown} ${className}`.trim()}>
    <p className="math-markdown-source">{source}</p>
    {failed ? <p role="alert">排版加载失败，已显示原文。</p> : <p role="status">正在加载排版…</p>}
  </div>;
}
