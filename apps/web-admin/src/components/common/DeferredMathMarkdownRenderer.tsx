import { useEffect, useState, type ReactElement } from "react";
import { MarkdownAsync } from "react-markdown";
import { MarkdownSourceFallback } from "./MarkdownSourceFallback";
import { hasMathElement, MathMarkdownFrame, mathMarkdownOptions, useMarkdownFootnotePrefix, type MarkdownMathRenderer } from "./mathMarkdownContent";
import { normalizeMathMarkdown, type MathMarkdownOptions } from "./mathMarkdownNormalization";

const renderMathOnDemand: MarkdownMathRenderer = async (tree, file) => {
  // 用实际语法树区分公式、普通代码、链接地址和转义分隔符；标记为 math 的围栏仍是公式。
  if (!hasMathElement(tree)) return;
  const { renderMarkdownMath } = await import("./mathMarkdownKatex");
  renderMarkdownMath(tree, file);
};

export default function DeferredMathMarkdownRenderer({ source, className, normalizeSource, promoteInlineMath, streaming }: Readonly<MathMarkdownOptions & {
  source: string;
  className: string;
  normalizeSource?: (source: string) => Promise<string>;
}>) {
  const footnotePrefix = useMarkdownFootnotePrefix();
  const [result, setResult] = useState<{ source: string; content: ReactElement | null }>();

  useEffect(() => {
    let current = true;
    async function renderSource() {
      const normalized = normalizeSource ? await normalizeSource(source) : source;
      const markdown = normalizeMathMarkdown(normalized, { promoteInlineMath, streaming });
      return MarkdownAsync(mathMarkdownOptions(markdown, footnotePrefix, renderMathOnDemand));
    }
    // 切题或关闭面板后，旧文稿的异步解析结果不能覆盖当前内容。
    void renderSource().then(
      (content) => { if (current) setResult({ source, content }); },
      () => { if (current) setResult({ source, content: null }); }
    );
    return () => { current = false; };
  }, [footnotePrefix, normalizeSource, promoteInlineMath, source, streaming]);

  if (result?.source !== source || !result.content) {
    return <MarkdownSourceFallback source={source} className={className} failed={result?.source === source} />;
  }
  return <MathMarkdownFrame className={className} footnotePrefix={footnotePrefix}>{result.content}</MathMarkdownFrame>;
}
