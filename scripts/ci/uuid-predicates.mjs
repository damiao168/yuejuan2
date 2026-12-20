import { createHash } from "node:crypto";

// 网关迁移使用普通 CREATE TABLE 和 ALTER TABLE 定义列。按表保存类型，
// 同名的 request_id 等字段在不同表中可能分别是 text 和 uuid。
export function readColumnTypes(migrations) {
  const columns = new Map();
  function record(table, name, type) {
    if (!columns.has(name)) columns.set(name, new Map());
    columns.get(name).set(table, type);
  }
  for (const source of migrations) {
    const ddl = source.toLowerCase().replace(/--[^\n]*|\/\*[\s\S]*?\*\//g, " ");
    for (const [, table, body] of ddl.matchAll(/\bcreate\s+table\s+(?:if\s+not\s+exists\s+)?(\w+)\s*\(([^;]*)\)\s*;/g)) {
      for (const [, name, type] of body.matchAll(/(?:^|,)\s*(\w+)\s+(\w+)\b/g)) record(table, name, type);
    }
    for (const [, table, body] of ddl.matchAll(/\balter\s+table\s+(?:if\s+exists\s+)?(\w+)([^;]*);/g)) {
      for (const [, name, type] of body.matchAll(/\b(?:add\s+column\s+(?:if\s+not\s+exists\s+)?|alter\s+column\s+)(\w+)\s+(?:type\s+)?(\w+)/g)) {
        if (!["set", "drop"].includes(type)) record(table, name, type);
      }
    }
  }
  return columns;
}

const sqlToken = /--[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:''|[^'])*'|"(?:""|[^"])*"|\$(?:\d+|%d)|[a-z_][\w$]*|::|<>|!=|<=|>=|\S/gi;
const identifier = /^(?:[a-z_][\w$]*|"(?:""|[^"])+")$/i;
const comparison = new Set(["=", "<>", "!=", "<", ">", "<=", ">=", "in", "is", "like", "ilike", "between", "not"]);
const clauseEnd = new Set(["select", "returning", "from", "join", "group", "order", "limit", "offset", "set", "values", "union", "window", "for"]);
const unquote = (token) => token?.replace(/^"|"$/g, "");

function queryScopes(tokens) {
  const stack = [];
  let scope = 0;
  return tokens.map((token, i) => {
    if (token === "(") {
      stack.push(scope);
      if (["select", "with"].includes(tokens[i + 1])) scope = i + 1;
    } else if (token === ")") scope = stack.pop() ?? 0;
    return scope;
  });
}

function isUUID(columns, tokens, scopes, start, name) {
  const types = columns.get(name);
  if (!types || ![...types.values()].includes("uuid")) return false;
  if ([...types.values()].every((type) => type === "uuid")) return true;

  const qualifier = tokens[start + 1] === "." ? unquote(tokens[start]) : undefined;
  const possible = [];
  for (let i = 0; i < tokens.length; i++) {
    if (scopes[i] !== scopes[start] || !["from", "join", "update", "into"].includes(tokens[i])) continue;
    const table = unquote(tokens[i + 1]);
    const alias = unquote(tokens[i + (tokens[i + 2] === "as" ? 3 : 2)]);
    if (types.has(table) && (!qualifier || qualifier === table || qualifier === alias)) possible.push(types.get(table));
  }
  // 独立拼接的过滤片段可能没有表名，保留已知 UUID 列的检查。
  return possible.length === 0 || possible.includes("uuid");
}

function castAt(tokens, position) {
  const standardCast = tokens[position] === "cast" && tokens[position + 1] === "(";
  if (tokens[position] === "(" && identifier.test(tokens[position - 1] ?? "") &&
      !["where", "and", "or", "not", "on", "having"].includes(tokens[position - 1])) return;
  const operand = position + (standardCast ? 2 : 0);
  let start = operand;
  while (tokens[start] === "(") start++;
  if (!identifier.test(tokens[start] ?? "") || tokens[start - 1] === ".") return;
  let last = start;
  while (tokens[last + 1] === "." && identifier.test(tokens[last + 2] ?? "")) last += 2;
  let end = last;
  for (let i = operand; i < start; i++) {
    end++;
    if (tokens[end] !== ")") return;
  }
  if (tokens[end + 1] !== (standardCast ? "as" : "::") || tokens[end + 2] !== "text") return;
  if (standardCast && tokens[end + 3] !== ")") return;
  return { start, name: unquote(tokens[last]), end: end + (standardCast ? 3 : 2) };
}

function isCompared(tokens, start, end) {
  // 可空列常用 COALESCE(id::text, '')。向外看一层才能区分等值过滤与输出投影。
  if (tokens[start - 2] === "coalesce" && tokens[start - 1] === "(" &&
      tokens[end + 1] === "," && tokens[end + 2]?.startsWith("'") && tokens[end + 3] === ")") {
    start -= 2;
    end += 3;
  }
  while (tokens[start - 1] === "(" && tokens[end + 1] === ")") {
    start--;
    end++;
  }
  return comparison.has(tokens[start - 1]) || comparison.has(tokens[end + 1]);
}

function predicateCasts(sql, columns) {
  if (!/(?:\bcast\s*\(|::\s*text\b)/i.test(sql)) return [];
  const tokens = [...sql.matchAll(sqlToken)].map(([token]) => token)
    .filter((token) => !token.startsWith("--") && !token.startsWith("/*"))
    .map((token) => /^['"]/.test(token) ? token : token.toLowerCase());
  const fields = [];
  const scopes = queryScopes(tokens);
  const stack = [];
  let predicate = true;
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i];
    if (token === "(") stack.push(predicate);
    else if (token === ")") predicate = stack.pop() ?? true;
    else if (["where", "having", "on", ";"].includes(token)) predicate = true;
    else if (clauseEnd.has(token)) predicate = false;
    if (!predicate) continue;
    const cast = castAt(tokens, i);
    if (cast && isCompared(tokens, i, cast.end) && isUUID(columns, tokens, scopes, cast.start, cast.name)) {
      fields.push(tokens.slice(i, cast.end + 1).join(" "));
    }
  }
  if (!fields.length) return [];
  // 用整段 SQL 的 token 指纹区分同一文件中写法相同的不同查询；换行和缩进不影响基线。
  const hash = createHash("sha256").update(JSON.stringify(tokens)).digest("hex").slice(0, 16);
  return fields.map((field) => `${field} @${hash}`);
}

export function uuidPredicateMatches(source, columns) {
  const matches = new Map();
  // Go 的两种字符串都可承载查询片段。先识别字符串，避免把注释、字符常量当成 SQL。
  const goToken = /\/\/[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\.|[^'\\])*'|`[^`]*`|"(?:\\.|[^"\\])*"/g;
  for (const literal of source.matchAll(goToken)) {
    const value = literal[0];
    if (value[0] !== "`" && value[0] !== '"') continue;
    let sql = value.slice(1, -1);
    if (value[0] === '"') sql = sql.replace(/\\(["\\nrt])/g, (_, char) => ({ n: "\n", r: "\r", t: "\t" })[char] ?? char);
    for (const key of predicateCasts(sql, columns)) matches.set(key, (matches.get(key) ?? 0) + 1);
  }
  return matches;
}

export function checkUUIDPredicateDebt(actual, baseline) {
  const failures = [];
  for (const path of new Set([...actual.keys(), ...Object.keys(baseline)])) {
    const matches = actual.get(path) ?? new Map();
    const allowed = baseline[path] ?? {};
    for (const key of new Set([...matches.keys(), ...Object.keys(allowed)])) {
      const count = matches.get(key) ?? 0;
      const budget = allowed[key] ?? 0;
      if (count > budget) failures.push(`${path}: ${key} UUID predicate casts to text (${count}, allowed ${budget}); compare native UUID values`);
      else if (count !== budget || budget === 0) failures.push(`${path}: reduce obsolete UUID predicate allowance for ${key} to ${count}`);
    }
  }
  return failures;
}
