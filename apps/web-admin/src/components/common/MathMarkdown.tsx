import { memo } from "react";
import ReactMarkdown from "react-markdown";
import { MathMarkdownFrame, mathMarkdownOptions, useMarkdownFootnotePrefix } from "./mathMarkdownContent";
import { renderMarkdownMath } from "./mathMarkdownKatex";
import { normalizeMathMarkdown, type MathMarkdownOptions } from "./mathMarkdownNormalization";

export { normalizeMathMarkdown, requiresDisplayMath } from "./mathMarkdownNormalization";
export type { MathMarkdownOptions } from "./mathMarkdownNormalization";

export const MathMarkdown = memo(function MathMarkdown({ children, className = "", promoteInlineMath = true, streaming = false }: Readonly<{ children: string; className?: string } & MathMarkdownOptions>) {
  const footnotePrefix = useMarkdownFootnotePrefix();
  if (!children.trim()) return null;

  const source = normalizeMathMarkdown(children, { promoteInlineMath, streaming });
  return <MathMarkdownFrame className={className} footnotePrefix={footnotePrefix}>
    <ReactMarkdown {...mathMarkdownOptions(source, footnotePrefix, renderMarkdownMath)} />
  </MathMarkdownFrame>;
});
