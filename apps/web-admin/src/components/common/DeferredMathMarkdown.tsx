import { lazy, memo, Suspense } from "react";
import { ErrorBoundary } from "./ErrorBoundary";
import { MarkdownSourceFallback } from "./MarkdownSourceFallback";
import type { MathMarkdownOptions } from "./mathMarkdownNormalization";
import styles from "./math-markdown.module.css";

const MarkdownRenderer = lazy(() => import("./DeferredMathMarkdownRenderer"));

type DeferredMathMarkdownProps = Readonly<MathMarkdownOptions & {
  children: string;
  className?: string;
  normalizeSource?: (source: string) => Promise<string>;
}>;

export const DeferredMathMarkdown = memo(function DeferredMathMarkdown({ children, className = "", normalizeSource, promoteInlineMath, streaming }: DeferredMathMarkdownProps) {
  if (!children.trim()) return null;

  // 只在可直接呈现为段落时跳过解析。缩进代码、编号列表和 GFM 自动链接仍走 Markdown。
  if (/^[\p{L}\p{N} .,，。；：、！？，:!?（）·…–—]+$/u.test(children) && !/^ {4}|^ {0,3}\d{1,9}\.(?: |$)|www\./iu.test(children)) {
    return <div className={`math-markdown ${styles.markdown} ${className}`.trim()}><p>{children.trim()}</p></div>;
  }
  return <ErrorBoundary resetKey={children} fallback={<MarkdownSourceFallback source={children} className={className} failed />}>
    <Suspense fallback={<MarkdownSourceFallback source={children} className={className} />}>
      <MarkdownRenderer source={children} className={className} normalizeSource={normalizeSource} promoteInlineMath={promoteInlineMath} streaming={streaming} />
    </Suspense>
  </ErrorBoundary>;
});
