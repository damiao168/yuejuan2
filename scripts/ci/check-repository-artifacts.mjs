import { execFileSync } from "node:child_process";
import legacyLimits from "./repository-artifact-limits.json" with { type: "json" };

const defaultLimit = 1024 * 1024;
const artifactPaths = [":(top)reports", ":(top)frontend-review-report", ":(top)lab/evals"];

function git(args, input) {
  return execFileSync("git", args, {
    encoding: "utf8",
    input,
    maxBuffer: 16 * 1024 * 1024,
  });
}

try {
  const files = [];
  // 以索引中的 Git 对象为准。本地校验暂存内容，CI 校验检出版本，两者都不受工作树覆盖影响。
  const index = git(["ls-files", "--stage", "--full-name", "-z", "--", ...artifactPaths]);
  for (const entry of index.split("\0").filter(Boolean)) {
    const separator = entry.indexOf("\t");
    const [mode, objectId, stage] = entry.slice(0, separator).split(" ");
    const path = entry.slice(separator + 1);
    if (path.startsWith("lab/evals/") && !path.toLowerCase().endsWith(".pdf")) continue;
    if (stage !== "0") throw new Error(`Resolve the Git index conflict at ${JSON.stringify(path)} first.`);
    if (mode === "100644" || mode === "100755") files.push({ path, objectId });
  }

  // 多个历史路径可能保存同一对象。只查询一次字节数，仍按每条路径分别执行上限。
  const objects = new Set(files.map(({ objectId }) => objectId));
  const sizes = new Map();
  if (objects.size > 0) {
    const info = git(["cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)"], [...objects].join("\n") + "\n");
    for (const line of info.trimEnd().split("\n")) {
      const [objectId, type, bytes] = line.split(" ");
      const size = Number(bytes);
      if (type !== "blob" || !Number.isSafeInteger(size)) {
        throw new Error(`Cannot read the Git blob size for ${objectId}.`);
      }
      sizes.set(objectId, size);
    }
    if (sizes.size !== objects.size) throw new Error("Git returned incomplete blob sizes.");
  }

  let violations = 0;
  for (const { path, objectId } of files) {
    const size = sizes.get(objectId);
    const limit = legacyLimits[path] ?? defaultLimit;
    if (size > limit) {
      console.error(`${JSON.stringify(path)}: ${size} bytes exceeds the ${limit}-byte limit.`);
      violations += 1;
    }
  }
  if (violations > 0) {
    console.error("Use output/ for local reports. See docs/audit-history-index.md for report and fixture guidance.");
    process.exitCode = 1;
  } else {
    console.log(`Repository artifact sizes passed (${files.length} Git index files checked).`);
  }
} catch (error) {
  console.error(`Repository artifact check failed: ${error.message}`);
  process.exitCode = 1;
}
