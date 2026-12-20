// @vitest-environment jsdom
import { createServer, type Server } from "node:http";
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { downloadFileBlob } from "./api/files";
import { useDesktopApp } from "./useDesktopApp";

describe("desktop HTTP session expiration", () => {
  let server: Server;
  let currentBearer: string;
  let revokedBearer: string;
  let deniedPaths: string[];
  let authenticatedRequests: string[];

  beforeEach(async () => {
    currentBearer = "";
    revokedBearer = "";
    deniedPaths = [];
    authenticatedRequests = [];
    let logins = 0;
    server = createServer(async (request, response) => {
      const path = new URL(request.url!, "http://127.0.0.1").pathname;
      const json = (status: number, body: unknown) => {
        response.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(body));
      };
      if (request.method === "POST" && path === "/api/v1/auth/token") {
        const chunks: Uint8Array[] = [];
        for await (const chunk of request) chunks.push(chunk);
        const { username } = JSON.parse(Buffer.concat(chunks).toString());
        currentBearer = `Bearer desktop-${++logins}`;
        json(200, {
          access_token: currentBearer.slice("Bearer ".length),
          token_type: "Bearer",
          expires_at: "2030-01-01T00:00:00Z",
          user: { id: username, username, tenant_id: "school-tenant", tenant_code: "school", display_name: username,
            status: "active", roles: ["teacher"], permissions: [], data_scope: {} }
        });
        return;
      }
      if (request.headers.authorization === revokedBearer) {
        deniedPaths.push(path);
        json(401, { error: { code: "unauthenticated" } });
        return;
      }
      if (request.headers.authorization !== currentBearer) {
        json(401, { error: { code: "unauthenticated" } });
        return;
      }
      authenticatedRequests.push(path);
      switch (path) {
        case "/api/v1/review-tasks":
          json(200, { tasks: [{ id: `task-${logins}`, exam_id: `exam-${logins}` }] });
          return;
        case "/api/v1/exams":
          json(200, { exams: [{ id: `exam-${logins}`, name: `exam name ${logins}` }] });
          return;
        case "/api/v1/system/status":
          json(200, { status: "healthy", service: `desktop gateway ${logins}` });
          return;
        default:
          json(404, { error: { code: "not_found" } });
      }
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("missing desktop HTTP fixture address");
    window.sessionStorage.setItem("edugrade.desktop.server_url", `http://127.0.0.1:${address.port}`);
  });

  afterEach(async () => {
    window.sessionStorage.clear();
    await new Promise<void>((resolve, reject) => {
      server.close((error) => error ? reject(error) : resolve());
      server.closeAllConnections();
    });
  });

  it.each([
    { username: "teacher-a", workspace: "diagnostics" },
    { username: "teacher-b", workspace: "tasks" },
  ])("clears online data on 401 and resumes only the original account's workspace ($username)", async ({ username, workspace }) => {
    const { result } = renderHook(useDesktopApp);
    const loginAs = async (name: string) => {
      act(() => {
        result.current.setTenantCode("school");
        result.current.setUsername(name);
        result.current.setPassword("synthetic");
      });
      await act(async () => { await result.current.handleLogin(); });
      expect(result.current.user?.id).toBe(name);
    };

    await loginAs("teacher-a");
    expect(result.current.workspace).toBe("tasks");
    await act(async () => { await result.current.handleLoadTasks(); });
    expect(result.current.tasks.map((task) => task.id)).toEqual(["task-1"]);
    expect(result.current.examNames).toEqual({ "exam-1": "exam name 1" });
    act(() => result.current.setWorkspace("diagnostics"));
    await act(async () => { await result.current.handleSystemStatusCheck(); });
    expect(result.current.serviceStatus?.service).toBe("desktop gateway 1");

    // HTTP 401 同时来自 JSON 检查和二进制下载。两条传输都携带同一个刚吊销的令牌。
    revokedBearer = currentBearer;
    await act(async () => {
      const [status, file] = await Promise.allSettled([
        result.current.handleSystemStatusCheck(),
        downloadFileBlob(result.current.client, "file-a")
      ]);
      expect(status.status).toBe("fulfilled");
      expect(file).toMatchObject({ status: "rejected", reason: { status: 401 } });
    });
    expect(deniedPaths.sort()).toEqual(["/api/v1/files/file-a/download", "/api/v1/system/status"]);
    expect(result.current.workspace).toBe("connect");
    expect(result.current.authError).toBe("登录状态已失效，请重新登录");
    expect(result.current.token).toBeNull();
    expect(result.current.user).toBeNull();
    expect(result.current.durableScopeKey).toBe("");
    expect(result.current.tasks).toEqual([]);
    expect(result.current.examNames).toEqual({});
    expect(result.current.serviceStatus).toBeNull();

    await loginAs(username);
    expect(result.current.workspace).toBe(workspace);
    expect(result.current.authError).toBeNull();
    expect(result.current.tasks).toEqual([]);
    expect(result.current.serviceStatus).toBeNull();
    await act(async () => { await result.current.handleLoadTasks(); });
    expect(result.current.tasks.map((task) => task.id)).toEqual(["task-2"]);
    expect(result.current.examNames).toEqual({ "exam-2": "exam name 2" });
    expect(authenticatedRequests.filter((path) => path === "/api/v1/review-tasks")).toHaveLength(2);
  });
});
