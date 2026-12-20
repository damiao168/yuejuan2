import { DeferredMathMarkdown } from "../../../../components/common/DeferredMathMarkdown";
import styles from "../../../../components/common/math-markdown.module.css";

async function normalizeSource(source: string) {
  const { normalizeGradingMathText } = await import("./gradingMathText");
  return normalizeGradingMathText(source);
}

export function GradingMathMarkdown({ children, className = "" }: Readonly<{ children: string; className?: string }>) {
  if (children.trim() === "-") return <div className={`math-markdown ${styles.markdown} grading-math-markdown ${className}`.trim()}>{children}</div>;
  return <DeferredMathMarkdown className={`grading-math-markdown ${className}`.trim()} normalizeSource={normalizeSource}>{children}</DeferredMathMarkdown>;
}
