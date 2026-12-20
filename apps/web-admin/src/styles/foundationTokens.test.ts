import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { componentColorValues } from "@edugrade/design-tokens";
import postcss from "postcss";
import { expect, it } from "vitest";

function customProperties(css: string) {
  const properties = new Map<string, string>();
  postcss.parse(css).walkRules(":root", (rule) => {
    rule.walkDecls(/^--/, (declaration) => {
      properties.set(declaration.prop, declaration.value);
    });
  });
  return properties;
}

const require = createRequire(import.meta.url);
const shared = customProperties(readFileSync(require.resolve("@edugrade/design-tokens/tokens.css"), "utf8"));

it("管理端旧变量全部从共享令牌取值并保留原有计算值", () => {
  const aliases = customProperties(readFileSync(new URL("./foundation.css", import.meta.url), "utf8"));
  const resolved = Object.fromEntries([...aliases].map(([name, alias]) => {
    const target = /^var\((--eg-[\w-]+)\)$/.exec(alias)?.[1];
    return [name, target && shared.get(target)];
  }));

  expect(resolved).toStrictEqual({
    "--primary": "#1677ff",
    "--success": "#52c41a",
    "--warning": "#ad6800",
    "--danger": "#c9363e",
    "--info": "#13c2c2",
    "--bg": "#f5f7fa",
    "--surface": "#ffffff",
    "--surface-soft": "#f9fafc",
    "--text": "#172033",
    "--text-muted": "#667085",
    "--border": "#e4e7ec",
    "--shadow": "0 12px 32px rgba(31, 35, 41, 0.08)",
    "--radius": "6px",
    "--radius-lg": "12px",
    "--surface-muted": "#f2f4f8",
    "--success-text": "#237804",
    "--danger-text": "#c9363e",
    "--hover-bg": "#f0f5ff",
    "--sidebar-width": "192px",
    "--sidebar-collapsed-width": "64px",
    "--workspace-padding": "16px"
  });
});

it("组件主题的具体色值与共享 CSS 色值一致", () => {
  expect(componentColorValues).toEqual({
    action: shared.get("--eg-color-action"),
    successAccent: shared.get("--eg-color-success-accent"),
    warning: shared.get("--eg-color-warning"),
    danger: shared.get("--eg-color-danger"),
    info: shared.get("--eg-color-info")
  });
});
