import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

const backendProxy = {
  "/api": "http://127.0.0.1:8080",
  "/ready": "http://127.0.0.1:8080"
};

function vendorChunk(id: string) {
  const marker = "/node_modules/";
  const start = id.lastIndexOf(marker);
  if (start < 0) return;
  const packageName = /^(?:@[^/]+\/)?[^/]+/.exec(id.slice(start + marker.length))?.[0];
  if (!packageName) return;
  if (/^(?:pdfjs-dist|pdf-lib|@pdf-lib\/.+|utif)$/.test(packageName)) return "vendor-pdf";
  if (packageName === "katex" || packageName === "rehype-katex") return "vendor-katex";
  if (/^(?:react-markdown|(?:remark|rehype|mdast)-.+|micromark(?:-.+)?)$/.test(packageName)) return "vendor-markdown-math";
  if (packageName === "antd") return "antd";
  // Ant Design 6 与底层控件分块，避免合并后超过单个首屏块上限。
  if (packageName.startsWith("@rc-component/")) return "antd-rc-components";
  if (packageName === "recharts") return "charts";
  if (packageName === "framer-motion") return "motion";
  return undefined;
}

function resolveMarkdownMathSyntax(): Plugin {
  return {
    name: "edugrade-resolve-markdown-math-syntax",
    apply: "build",
    enforce: "pre",
    async resolveId(source, importer) {
      if (source !== "micromark-extension-math" || !importer?.endsWith("/node_modules/remark-math/lib/index.js")) return;
      const entry = await this.resolve(source, importer, { skipSelf: true });
      if (!entry || !entry.id.endsWith("/index.js")) this.error("Cannot resolve the micromark math syntax entry");
      // remark-math 只导入分词器。锁定依赖的公共入口还转出加载 KaTeX 的 HTML 渲染器。
      // 相邻语法文件变更时让生产构建失败，再核对普通 Markdown 的网络边界。
      const syntax = entry.id.replace(/\/index\.js$/, "/lib/syntax.js");
      return { ...entry, id: syntax };
    }
  };
}

function checkInitialVendorModules(): Plugin {
  return {
    name: "edugrade-check-initial-vendor-modules",
    apply: "build",
    generateBundle(_options, bundle) {
      const chunks = Object.values(bundle).filter((output) => output.type === "chunk");
      const deferredDomains = new Set(["vendor-pdf", "vendor-markdown-math", "vendor-katex"]);
      const noKatex = new Set(["vendor-katex"]);
      const entryChecks = [
        ["/index.html", deferredDomains],
        ["/src/pages/GradingWorkbenchPage.tsx", deferredDomains],
        ["/src/components/common/DeferredMathMarkdownRenderer.tsx", noKatex],
        ["/src/features/grading/workbench/components/gradingMathText.ts", noKatex]
      ] as const;
      for (const [source, blocked] of entryChecks) {
        const entry = chunks.find((chunk) => chunk.facadeModuleId?.endsWith(source));
        if (!entry) this.error(`Missing build entry ${source}`);
        const importedBy = new Map<string, string | undefined>([[entry.fileName, undefined]]);
        const pending = [entry.fileName];
        while (pending.length) {
          const fileName = pending.pop();
          if (!fileName) break;
          const chunk = bundle[fileName];
          if (chunk?.type !== "chunk") continue;
          // 用实际模块识别重库，避免改 chunk 名或把重库并入其他包后漏检。这里只追踪静态引用。
          for (const moduleId of chunk.moduleIds) {
            const domain = vendorChunk(moduleId);
            if (domain && blocked.has(domain)) {
              const chain: string[] = [];
              for (let name: string | undefined = fileName; name; name = importedBy.get(name)) chain.unshift(name);
              this.error(`${source} loads ${domain} statically via ${chain.join(" -> ")}`);
            }
          }
          for (const dependency of chunk.imports) {
            if (importedBy.has(dependency)) continue;
            importedBy.set(dependency, fileName);
            pending.push(dependency);
          }
        }
      }
    }
  };
}

export default defineConfig({
  plugins: [react(), resolveMarkdownMathSyntax(), checkInitialVendorModules()],
  build: {
    manifest: true,
    rollupOptions: {
      output: {
        // 共享依赖由 Rollup 按引用归组，避免重包把入口使用的 React 等依赖一并带走。
        onlyExplicitManualChunks: true,
        manualChunks(id) {
          const vendor = vendorChunk(id);
          // 有些页面只静态引用 PDF Worker 的 URL，解析器仍等到打开 PDF 时再加载。
          if (vendor === "vendor-pdf" && id.endsWith("?url")) return;
          return vendor;
        }
      }
    }
  },
  server: {
    port: 5173,
    proxy: backendProxy
  },
  preview: {
    port: 4173,
    proxy: backendProxy
  }
});
