import { createContext, useContext, useMemo, type ReactNode } from "react";
import type { SessionUser } from "./session";

interface AuthContextValue {
  user: SessionUser;
  permissions: readonly string[];
  hasPermission: (permission: string) => boolean;
  scope: SessionUser["organizationScope"];
  logout: () => void;
  onProfileSaved?: (displayName: string, loginIdentityChanged: boolean) => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

// 会话由 AppShell 恢复和清理；这里只发布已通过外壳检查的身份。
export function AuthProvider({ user, logout, onProfileSaved, children }: Readonly<{
  user: SessionUser;
  logout: () => void;
  onProfileSaved?: AuthContextValue["onProfileSaved"];
  children: ReactNode;
}>) {
  const value = useMemo<AuthContextValue>(() => ({
    user,
    permissions: user.permissions,
    hasPermission: (permission) => user.permissions.includes(permission),
    scope: user.organizationScope,
    logout,
    onProfileSaved,
  }), [user, logout, onProfileSaved]);
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const auth = useContext(AuthContext);
  if (!auth) throw new Error("useAuth requires AuthProvider");
  return auth;
}
