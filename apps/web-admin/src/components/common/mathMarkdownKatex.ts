import katex from "katex";
import rehypeKatex from "rehype-katex";
import "katex/dist/katex.min.css";

export const renderMarkdownMath = rehypeKatex({
  strict: "warn",
  trust: false,
  output: "htmlAndMathml",
  maxExpand: 1000,
  maxSize: 10,
  errorColor: "#b42318"
});

export function canRenderBareFormula(value: string) {
  try {
    katex.renderToString(value, { throwOnError: true, trust: false, strict: "ignore", maxExpand: 1000, maxSize: 10 });
    return true;
  } catch { return false; }
}
