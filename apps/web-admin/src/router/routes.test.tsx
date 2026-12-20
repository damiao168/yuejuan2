import { describe, expect, it } from "vitest";
import {
  createRouteRegistry,
  hasRouteAccess,
  notFoundRoute,
  routeFromPath,
  shouldEnableMockRoutes
} from "./routes";
import type { SessionUser } from "../auth/session";

const mockPaths = ["/permissions", "/quality", "/review", "/settings"];

describe("route registration boundary", () => {
  it("registers only production-ready routes in the production registry", () => {
    const registry = createRouteRegistry(false);

    expect(registry.length).toBeGreaterThan(0);
    expect(registry.every((route) => route.productionReady && !route.mock)).toBe(true);
    expect(registry.some((route) => mockPaths.includes(route.path))).toBe(false);
  });

  it("keeps mock routes available only for explicit development and demo registries", () => {
    const registry = createRouteRegistry(true);

    expect(registry.filter((route) => route.mock).map((route) => route.path).sort()).toEqual(mockPaths);
  });

  it("does not resolve a mock deep link against the production registry", () => {
    const registry = createRouteRegistry(false);

    expect(routeFromPath("/review", registry)).toBe(notFoundRoute);
    expect(routeFromPath("/dashboard", registry).path).toBe("/dashboard");
  });

  it("keeps answer-sheet import reachable without duplicating it in the global navigation", () => {
    const capture = createRouteRegistry(false).find((route) => route.path === "/capture");
    expect(capture).toMatchObject({ productionReady: true, navigation: false });
  });
  it("keeps one combined account settings navigation entry and supports the old security link", () => {
    const accountRoutes = createRouteRegistry(false).filter(route => route.path.startsWith("/account/"));
    expect(accountRoutes.filter(route => route.navigation !== false).map(route => route.path)).toEqual(["/account/profile"]);
    expect(accountRoutes.find(route => route.path === "/account/profile")?.title).toBe("个人信息与账户安全");
    expect(accountRoutes.find(route => route.path === "/account/sessions")).toMatchObject({ title: "个人信息与账户安全", navigation: false });
  });

  it("shows AI chat only in the school administrator workspace", () => {
    const chat = createRouteRegistry(false).find((route) => route.path === "/ai-chat");
    expect(chat).toBeDefined();
    const base = {
      id: "user", username: "admin", displayName: "Admin", name: "Admin", role: "school_admin",
      roles: ["school_admin"], tenant: "demo", school: "Demo", currentExam: "",
      permissions: [], publicComputer: false,
      organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school"], gradeIds: [], classIds: [] }
    } satisfies SessionUser;
    expect(hasRouteAccess(base, chat!, "admin")).toBe(true);
    expect(hasRouteAccess({ ...base, roles: ["tenant_admin"], role: "tenant_admin" }, chat!, "admin")).toBe(false);
    expect(hasRouteAccess({ ...base, roles: ["platform_admin"], role: "platform_admin" }, chat!, "admin")).toBe(false);
  });

  it("restricts the production model management deep link to authorized platform administrators", () => {
    const route = routeFromPath("/admin/platform/model-config", createRouteRegistry(false));
    expect(route.path).toBe("/platform/model-config");
    const platformAdmin = {
      id: "user", username: "admin", displayName: "Admin", name: "Admin", role: "platform_admin",
      roles: ["platform_admin"], tenant: "platform", school: "", currentExam: "",
      permissions: [], publicComputer: false,
      organizationScope: { resolved: true, tenantWide: true, schoolIds: [], gradeIds: [], classIds: [] }
    } satisfies SessionUser;

    expect(hasRouteAccess(null, route, "admin")).toBe(false);
    expect(hasRouteAccess({ ...platformAdmin, permissions: ["model:read"] }, route, "admin")).toBe(false);
    for (const permission of ["model:config:manage", "model:provider:manage"]) {
      expect(hasRouteAccess({ ...platformAdmin, permissions: [permission] }, route, "admin")).toBe(true);
    }
    expect(hasRouteAccess({
      ...platformAdmin, role: "school_admin", roles: ["school_admin"],
      tenant: "school", permissions: ["model:config:manage"],
    }, route, "admin")).toBe(false);
  });

  it("cannot enable mock routes by setting the feature flag in production", () => {
    expect(shouldEnableMockRoutes({
      DEV: false,
      MODE: "production",
      VITE_ENABLE_MOCK_ROUTES: "true"
    })).toBe(false);
    expect(shouldEnableMockRoutes({ DEV: false, MODE: "demo" })).toBe(true);
  });
});
