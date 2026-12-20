import fs from "node:fs";
import path from "node:path";

const HTTP_METHODS = ["get", "post", "put", "patch", "delete"];

export function readOpenApi(file) {
  return JSON.parse(fs.readFileSync(file, "utf8"));
}

function refName(ref) {
  return ref.split("/").at(-1);
}

function propertyKey(value) {
  return JSON.stringify(value);
}

function objectSchemaToType(schema, inheritedProperties = {}) {
  const required = new Set(schema.required ?? []);
  // required-only 分支沿用主体的字段类型，只要求该分支列出的键；不能退化成 unknown。
  const definitions = { ...schema.properties };
  for (const name of required) if (!Object.hasOwn(definitions, name)) definitions[name] = inheritedProperties[name] ?? {};
  const properties = Object.entries(definitions).map(([name, child]) => {
    return `${propertyKey(name)}${required.has(name) ? "" : "?"}: ${schemaToType(child)};`;
  });
  const objectType = properties.length ? `{ ${properties.join(" ")} }` : "Record<string, unknown>";
  if (schema.additionalProperties === true) {
    return properties.length ? `(${objectType} & Record<string, unknown>)` : "Record<string, unknown>";
  }
  if (schema.additionalProperties && typeof schema.additionalProperties === "object") {
    const additionalType = schemaToType(schema.additionalProperties);
    if (!properties.length) return `Record<string, ${additionalType}>`;
    // TS索引签名也覆盖已声明键；联合其显式类型，避免合法命名属性被字典值类型排除。
    const indexType = [...new Set([additionalType, ...Object.values(definitions).map((item) => schemaToType(item))])].join(" | ");
    return `(${objectType} & Record<string, ${indexType}>)`;
  }
  if (!properties.length && schema.additionalProperties === false) return "Record<string, never>";
  return objectType;
}

function primitiveSchemaToType(schema) {
  if (schema.type === "string") return schema.format === "binary" ? "Blob | ArrayBuffer | Uint8Array" : "string";
  if (schema.type === "integer" || schema.type === "number") return "number";
  if (schema.type === "boolean") return "boolean";
  if (schema.type === "null") return "null";
  return "unknown";
}

export function schemaToType(schema, inheritedProperties = {}) {
  if (!schema || typeof schema !== "object") return "unknown";
  // 引用仍优先于 const、type 和 allOf；nullable 描述引用允许的空值，不能随提前返回丢掉。
  if (schema.$ref) {
    const reference = refName(schema.$ref);
    return schema.nullable ? `${reference} | null` : reference;
  }

  let result;
  if (Object.hasOwn(schema, "const")) {
    result = JSON.stringify(schema.const);
  } else if (Array.isArray(schema.enum)) {
    result = schema.enum.map((value) => JSON.stringify(value)).join(" | ") || "never";
  } else if (Array.isArray(schema.type)) {
    // OpenAPI 3.1 用 type 联合声明可空值；各类型分支共用字段约束，组合只在外层相交一次。
    const branches = [...new Set(schema.type)].map((type) => {
      const branch = { ...schema, type };
      for (const key of ["oneOf", "anyOf", "allOf", "nullable"]) delete branch[key];
      return schemaToType(branch, inheritedProperties);
    });
    result = [...new Set(branches)].join(" | ") || "never";
  } else if (schema.type === "array") {
    result = `Array<${schemaToType(schema.items)}>`;
  } else if (schema.type === "object" || !schema.type && (schema.properties || Object.hasOwn(schema, "additionalProperties") || schema.required)) {
    result = objectSchemaToType(schema, inheritedProperties);
  } else {
    result = primitiveSchemaToType(schema);
  }

  // JSON Schema 的组合与同层约束同时成立；主体必须保留，unknown只作为交集的中性元素。
  const context = { ...inheritedProperties, ...schema.properties };
  const constraints = result === "unknown" ? [] : [result];
  for (const keyword of ["oneOf", "anyOf", "allOf"]) {
    if (!Array.isArray(schema[keyword])) continue;
    const branches = schema[keyword].map((item) => schemaToType(item, context));
    if (keyword === "allOf") constraints.push(...branches);
    else constraints.push(branches.join(" | ") || "never");
  }
  result = constraints.includes("never") ? "never" : constraints.length > 1 ? constraints.map((item) => `(${item})`).join(" & ") : constraints[0] ?? "unknown";

  return schema.nullable ? `${result} | null` : result;
}

function resolveParameter(spec, parameter) {
  if (!parameter?.$ref) return parameter;
  return spec.components?.parameters?.[refName(parameter.$ref)] ?? parameter;
}

function resolveResponse(spec, response) {
  return response?.$ref ? spec.components?.responses?.[refName(response.$ref)] : response;
}

function binaryResponse(spec, operation) {
  return Object.entries(operation.responses ?? {}).some(([status, response]) => /^2\d\d$/.test(status) &&
    Object.values(resolveResponse(spec, response)?.content ?? {}).some(({ schema }) => schema?.type === "string" && schema.format === "binary"));
}

function responseSchema(spec, operation) {
  if (binaryResponse(spec, operation)) return "ApiBlobResponse";
  for (const [status, responseOrRef] of Object.entries(operation.responses ?? {})) {
    if (!/^2\d\d$/.test(status)) continue;
    const response = resolveResponse(spec, responseOrRef);
    const schema = response?.content?.["application/json"]?.schema;
    if (schema) return schemaToType(schema);
    if (status === "204") return "void";
  }
  return "unknown";
}

// 生成器仅处理已约定的正文格式。名单 CSV 要保留原文，不能被 JSON 字符串转义。
function requestBodyDescriptor(operation) {
  const content = operation.requestBody?.content;
  const json = content?.["application/json"]?.schema;
  if (json) return { schema: json, contentType: "application/json", json: true };
  const octetStream = content?.["application/octet-stream"]?.schema;
  if (octetStream) return { schema: octetStream, contentType: "application/octet-stream", json: false };
  const csv = content?.["text/csv"]?.schema;
  if (csv) return { schema: csv, contentType: "text/csv; charset=utf-8", json: false };
  return undefined;
}

function operationEntries(spec) {
  const entries = [];
  for (const [pathTemplate, pathItem] of Object.entries(spec.paths ?? {})) {
    for (const method of HTTP_METHODS) {
      const operation = pathItem[method];
      if (!operation) continue;
      if (!operation.operationId) {
        throw new Error(`${method.toUpperCase()} ${pathTemplate} is missing operationId`);
      }
      const parameters = [...(pathItem.parameters ?? []), ...(operation.parameters ?? [])].map((item) =>
        resolveParameter(spec, item)
      );
      entries.push({ method, pathTemplate, operation, parameters });
    }
  }
  return entries;
}

function parameterObject(parameters, location) {
  const selected = parameters.filter((parameter) => parameter?.in === location);
  if (!selected.length) return undefined;
  return `{ ${selected
    .map((parameter) => {
      const optional = parameter.required ? "" : "?";
      return `${propertyKey(parameter.name)}${optional}: ${schemaToType(parameter.schema)};`;
    })
    .join(" ")} }`;
}

export function generateTypes(spec) {
  const schemas = spec.components?.schemas ?? {};
  const body = Object.entries(schemas)
    .map(([name, schema]) => `export type ${name} = ${schemaToType(schema)};`)
    .join("\n\n");
  const componentMap = Object.keys(schemas)
    .map((name) => `    ${propertyKey(name)}: ${name};`)
    .join("\n");
  return `${banner()}${body}\n\nexport interface components {\n  schemas: {\n${componentMap}\n  };\n}\n`;
}

export function generateClient(spec) {
  const entries = operationEntries(spec);
  const operationTypes = entries
    .map(({ operation, parameters }) => {
      const fields = [];
      const pathType = parameterObject(parameters, "path");
      const queryType = parameterObject(parameters, "query");
      const headerType = parameterObject(parameters, "header");
      if (pathType) fields.push(`path: ${pathType};`);
      if (queryType) {
        const hasRequiredQuery = parameters.some((parameter) => parameter?.in === "query" && parameter.required);
        fields.push(`query${hasRequiredQuery ? "" : "?"}: ${queryType};`);
      }
      if (headerType) {
        const hasRequiredHeader = parameters.some((parameter) => parameter?.in === "header" && parameter.required);
        fields.push(`headers${hasRequiredHeader ? "" : "?"}: ${headerType};`);
      }
      const request = requestBodyDescriptor(operation);
      if (request) fields.push(`body${operation.requestBody.required ? "" : "?"}: ${schemaToType(request.schema)};`);
      fields.push("signal?: AbortSignal;");
      return `  ${propertyKey(operation.operationId)}: { args: { ${fields.join(" ")} }; response: ${responseSchema(spec, operation)}; };`;
    })
    .join("\n");

  const referencedSchemas = Object.keys(spec.components?.schemas ?? {}).filter((name) => {
    const escapedName = name.replace(/[.*+?^${}()|[\\]\\\\]/g, String.raw`\$&`);
    return new RegExp(String.raw`\b${escapedName}\b`).test(operationTypes);
  });

  const methods = entries
    .map(({ method, pathTemplate, operation, parameters }) => {
      const operationId = operation.operationId;
      // 仅完全没有必填路径、查询、请求头或正文时，生成的方法才允许省略整个参数对象。
      const hasRequiredArgs =
        parameters.some((parameter) => parameter?.in === "path" || parameter?.required) ||
        Boolean(operation.requestBody?.required);
      const args = `args: operations[${propertyKey(operationId)}]["args"]${hasRequiredArgs ? "" : " = {}"}`;
      const pathExpression = parameters.some((parameter) => parameter?.in === "path")
        ? `fillPath(${JSON.stringify(pathTemplate)}, args.path)`
        : JSON.stringify(pathTemplate);
      const queryExpression = parameters.some((parameter) => parameter?.in === "query")
        ? `appendQuery(${pathExpression}, args.query)`
        : pathExpression;
      const request = requestBodyDescriptor(operation);
      const initParts = [`method: ${JSON.stringify(method.toUpperCase())}`, "signal: args.signal"];
      if (request) {
        initParts.push(request.json ? "body: args.body === undefined ? undefined : JSON.stringify(args.body)" : "body: args.body as BodyInit");
        if (!request.json) initParts.push(`headers: { "Content-Type": ${JSON.stringify(request.contentType)}, ...Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) }`);
        else if (parameters.some((parameter) => parameter?.in === "header")) {
          initParts.push("headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)]))");
        }
      } else if (parameters.some((parameter) => parameter?.in === "header")) {
        initParts.push("headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)]))");
      }
      const transport = binaryResponse(spec, operation) ? "requestBlob" : "request";
      // 下载响应不能交给 JSON transport，否则客户端会尝试把图片或文件内容解析为 JSON。
      const transportCheck = transport === "requestBlob"
        ? '\n    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));'
        : "";
      const deprecated = operation.deprecated === true ? "  /** @deprecated */\n" : "";
      return `${deprecated}  ${operationId}(${args}): Promise<operations[${propertyKey(operationId)}]["response"]> {\n    const requestPath = ${queryExpression};${transportCheck}\n    return this.transport.${transport}(requestPath, { ${initParts.join(", ")} });\n  }`;
    })
    .join("\n\n");

  const transportTypes = entries.some(({ operation }) => binaryResponse(spec, operation)) ? "ApiBlobResponse, ApiTransport" : "ApiTransport";
  return `${banner()}import type { ${transportTypes} } from "../runtime";\nimport { appendQuery, fillPath } from "../runtime";\nimport type {\n${referencedSchemas
    .map((name) => `  ${name}`)
    .join(",\n")}\n} from "./types";\n\nexport interface operations {\n${operationTypes}\n}\n\nexport class EduGradeApi {\n  constructor(private readonly transport: ApiTransport) {}\n\n${methods}\n}\n`;
}

// 基线仅保留白名单字段，描述文字不会进入兼容性比较；它不是原始契约的完整副本。
function normalizeSchema(schema) {
  if (!schema || typeof schema !== "object") return schema ?? null;
  if (Array.isArray(schema)) return schema.map(normalizeSchema);
  const result = {};
  for (const key of ["$ref", "type", "format", "nullable", "required", "const", "enum", "properties", "items", "oneOf", "anyOf", "allOf", "additionalProperties"]) {
    if (!Object.hasOwn(schema, key)) continue;
    // properties 的键是业务字段名；不能把字段映射再次当成schema做关键字过滤。
    if (key === "properties") result[key] = Object.fromEntries(Object.entries(schema[key]).map(([name, value]) => [name, normalizeSchema(value)]));
    else if (["const", "enum"].includes(key)) result[key] = structuredClone(schema[key]);
    else result[key] = normalizeSchema(schema[key]);
  }
  return result;
}

export function createBreakingBaseline(spec) {
  const operations = {};
  for (const { method, pathTemplate, operation, parameters } of operationEntries(spec)) {
    operations[`${method.toUpperCase()} ${pathTemplate}`] = {
      operationId: operation.operationId,
      parameters: parameters.map((parameter) => ({
        in: parameter.in,
        name: parameter.name,
        required: Boolean(parameter.required),
        schema: normalizeSchema(parameter.schema)
      })),
      requestBody: operation.requestBody
        ? {
            required: Boolean(operation.requestBody.required),
            schema: normalizeSchema(requestBodyDescriptor(operation)?.schema)
          }
        : null,
      response: normalizeSchema(
        Object.entries(operation.responses ?? {})
          .filter(([status]) => /^2\d\d$/.test(status))
          .map(([, response]) => response?.content?.["application/json"]?.schema)
          .find(Boolean)
      )
    };
  }
  const schemas = Object.fromEntries(
    Object.entries(spec.components?.schemas ?? {}).map(([name, schema]) => [name, normalizeSchema(schema)])
  );
  return { openapi: spec.openapi, operations, schemas };
}

export function stableJson(value) {
  return `${JSON.stringify(value, null, 2)}\n`;
}

function verifyArtifactPath(file, opened) {
  const current = fs.statSync(file, { bigint: true });
  // 这里只决定本次能否报告成功，之后不按路径重新读写；打开后被替换或删除的产物必须交由调用方重试。
  if (current.dev !== opened.dev || current.ino !== opened.ino) throw new Error(`Generated artifact path changed while open: ${file}`);
}

function readonlyArtifactUnchanged(file, content, originalError) {
  // 只读产物仅在内容和路径身份均未变化时通过；这个分支不能再按路径打开写入。
  const descriptor = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0));
  try {
    const opened = fs.fstatSync(descriptor, { bigint: true });
    if (!opened.isFile()) throw originalError;
    if (fs.readFileSync(descriptor, "utf8") !== content) return false;
    verifyArtifactPath(file, opened);
    return true;
  } finally { fs.closeSync(descriptor); }
}

function openExistingArtifact(file, content) {
  // undefined 表示路径缺失，可尝试排他创建；null 表示只读内容已校验，无需交出写入描述符。
  try {
    return { descriptor: fs.openSync(file, fs.constants.O_RDWR | (fs.constants.O_NONBLOCK ?? 0)), created: false };
  } catch (error) {
    if (error.code === "EACCES" || error.code === "EPERM") {
      if (readonlyArtifactUnchanged(file, content, error)) return null;
      throw error;
    }
    if (error.code === "ENOENT") return undefined;
    throw error;
  }
}

function openArtifactForUpdate(file, content) {
  // 已有文件用 r+ 保留权限及 Windows 兼容性；缺失时排他创建，最多尝试三轮。
  // 另一进程抢先创建时重新打开它，不能使用截断模式；null 沿用已完成只读校验的结果。
  for (let attempt = 0; attempt < 3; attempt += 1) {
    const existing = openExistingArtifact(file, content);
    if (existing !== undefined) return existing;
    try { return { descriptor: fs.openSync(file, "wx+"), created: true }; }
    catch (createError) {
      if (createError.code !== "EEXIST" || attempt >= 2) throw createError;
    }
  }
  throw new Error(`Generated artifact could not be opened: ${file}`);
}

export function writeIfChanged(file, content) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  const openedArtifact = openArtifactForUpdate(file, content);
  if (openedArtifact === null) return false;
  const { descriptor, created } = openedArtifact;
  try {
    // 链接按系统规则在打开时解析；内容比较和写入绑定同一文件，路径身份另在返回前核对。
    const opened = fs.fstatSync(descriptor, { bigint: true });
    if (!opened.isFile()) throw new Error(`Generated artifact is not a regular file: ${file}`);
    if (fs.readFileSync(descriptor, "utf8") === content) { verifyArtifactPath(file, opened); return created; }
    const buffer = Buffer.from(content, "utf8");
    // 读取已移动文件位置，必须从字节 0 写入；短写继续补齐，写入失败直接报错，不能返回生成成功。
    for (let offset = 0; offset < buffer.length;) {
      const written = fs.writeSync(descriptor, buffer, offset, buffer.length - offset, offset);
      if (written === 0) throw new Error(`Generated artifact write made no progress: ${file}`);
      offset += written;
    }
    fs.ftruncateSync(descriptor, buffer.length);
    verifyArtifactPath(file, opened);
    return true;
  } finally { fs.closeSync(descriptor); }
}

function banner() {
  return "// Generated from services/api-gateway/openapi/edugrade-api.openapi.json. DO NOT EDIT.\n\n";
}
