import { readFileSync } from "node:fs";

const read = (path) => readFileSync(new URL("../../" + path, import.meta.url), "utf8");
const modulePath = "services/api-gateway/go.mod";
const version = read(modulePath).match(/^go (\d+\.\d+\.\d+)\s*$/m)?.[1];
if (!version) throw new Error(`${modulePath} must pin an exact Go patch version`);

// CI 直接读取 go.mod。镜像和文档里的默认版本由门禁同步核对。
const expectations = [
  ["services/api-gateway/Dockerfile", /^(?:ARG GO_BUILD_IMAGE=)golang:(\d+\.\d+\.\d+)-alpine\s*$/gm],
  ["infra/docker-compose/.env.example", /^EDUGRADE_GO_BUILD_IMAGE=golang:(\d+\.\d+\.\d+)-alpine\s*$/gm],
  ["infra/docker-compose/docker-compose.yml", /^\s*GO_BUILD_IMAGE: \$\{EDUGRADE_GO_BUILD_IMAGE:-golang:(\d+\.\d+\.\d+)-alpine\}\s*$/gm],
  ["README.md", /^- Go (\d+\.\d+\.\d+)[,，]/gm],
];
for (const [file, pattern] of expectations) {
  const versions = [...read(file).matchAll(pattern)].map(([, value]) => value);
  if (!versions.length || versions.some((value) => value !== version)) {
    throw new Error(`${file} must use Go ${version} from ${modulePath} (found ${versions.join(", ") || "no version"})`);
  }
}

const ciPath = ".github/workflows/ci.yml";
const workflow = read(ciPath);
const steps = [...workflow.matchAll(/^(?: {6}- | {8})uses:[ \t]+actions\/setup-go@[^\r\n]+\r?\n((?:^ {10,}[^\r\n]*\r?\n|^ {8}with:[ \t]*\r?\n)*)/gm)];
if (!steps.length || steps.some(([, block]) => !/^ {10}go-version-file: services\/api-gateway\/go\.mod\s*$/m.test(block)
  || /^ {10}go-version:/m.test(block))) {
  throw new Error(`${ciPath} setup-go steps must use only go-version-file: ${modulePath}`);
}

console.log(`Go ${version} matches ${steps.length} CI setup steps, the Dockerfile, Compose defaults, and README.`);
