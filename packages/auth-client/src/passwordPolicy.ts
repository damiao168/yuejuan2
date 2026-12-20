export const PASSWORD_MAXIMUM_BYTES = 1024;

export function isWithinUtf8ByteLimit(value: string, limit: number): boolean {
  return new TextEncoder().encode(value).byteLength <= limit;
}

export function passwordMinimumForRoles(roles: readonly string[]): number {
  return roles.some(role => ["school_admin", "tenant_admin", "platform_admin"].includes(role)) ? 12 : 8;
}

export function newPasswordProblem(value: string, minimum = 8) {
  // 服务端按字符数核对下限，按 UTF-8 字节数核对上限。保留原字符，禁止全空白密码。
  if (Array.from(value).length < minimum) return "too_short";
  if (!value.trim()) return "whitespace_only";
  if (!isWithinUtf8ByteLimit(value, PASSWORD_MAXIMUM_BYTES)) return "too_long";
  return undefined;
}
