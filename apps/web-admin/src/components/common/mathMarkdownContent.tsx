import { useId, type ReactNode } from "react";
import type { Root, RootContent } from "hast";
import type { Options } from "react-markdown";
import rehypeHighlight from "rehype-highlight";
import type rehypeKatex from "rehype-katex";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import { mathTablePipeToken } from "./mathMarkdownNormalization";
import { MarkdownFootnoteContext, mathMarkdownComponents } from "./mathMarkdownRenderers";
import { rehypeCollectReferences } from "./markdownReferences";
import styles from "./math-markdown.module.css";

export type MarkdownMathRenderer = (...parameters: Parameters<ReturnType<typeof rehypeKatex>>) => void | Promise<void>;

function isMathElement(node: Root | RootContent) {
  const classes = node.type === "element" ? node.properties.className : undefined;
  return Array.isArray(classes) && classes.some((name) => name === "language-math" || name === "math-inline" || name === "math-display");
}

export function hasMathElement(node: Root | RootContent): boolean {
  return isMathElement(node) || ("children" in node && node.children.some(hasMathElement));
}

function rehypeRestoreMathPipes() {
  return (tree: Root) => {
    const visit = (node: Root | RootContent, insideMath = false) => {
      const math = insideMath || isMathElement(node);
      if (math && node.type === "text") node.value = node.value.split(mathTablePipeToken).join("|");
      if ("children" in node) node.children.forEach((child) => visit(child, math));
    };
    visit(tree);
  };
}

function rehypeRenderMath(renderer: MarkdownMathRenderer) {
  return renderer;
}

export function mathMarkdownOptions(source: string, footnotePrefix: string, renderMath: MarkdownMathRenderer): Options {
  return {
    children: source,
    skipHtml: true,
    remarkRehypeOptions: { clobberPrefix: footnotePrefix, footnoteLabel: "注释", footnoteBackLabel: "返回引用" },
    remarkPlugins: [[remarkGfm, { singleTilde: false }], [remarkMath, { singleDollarTextMath: true }]],
    rehypePlugins: [rehypeRestoreMathPipes, [rehypeCollectReferences, { prefix: footnotePrefix }], [rehypeRenderMath, renderMath],
      [rehypeHighlight, { detect: false, plainText: ["text", "txt", "plain", "plaintext", "mermaid"] }]],
    components: mathMarkdownComponents
  };
}

export function useMarkdownFootnotePrefix() {
  return `markdown-${useId().replace(/:/g, "")}-`;
}

export function MathMarkdownFrame({ children, className, footnotePrefix }: Readonly<{
  children: ReactNode;
  className: string;
  footnotePrefix: string;
}>) {
  return <MarkdownFootnoteContext value={footnotePrefix}>
    <div className={`math-markdown ${styles.markdown} ${className}`.trim()}>{children}</div>
  </MarkdownFootnoteContext>;
}
