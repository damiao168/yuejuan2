import assert from "node:assert/strict";
import { readWorkerCompose } from "./ci/compose-worker-config.mjs";

// 全部 profile 都打开时也不能恢复已退役的代理。独立进程和网关继承同一阅卷开关。
for (const [profile, enabled] of [[undefined, "true"], ["*", "false"]]) {
  const { services } = readWorkerCompose(profile, { EDUGRADE_AI_GRADING_ENABLED: enabled });
  assert.ok(!services["subjective-grading-worker"], "Compose still defines the retired subjective grading proxy");
  const gateway = services["api-gateway"];
  const worker = services["edugrade-worker"];
  assert.ok(gateway?.image && worker?.image, "Compose must define both API Gateway and Go Worker images");
  assert.equal(worker.image, gateway.image, "Go Worker must use the signed API Gateway image");
  assert.deepEqual(worker.entrypoint, ["edugrade-worker"], "Go Worker must start through its dedicated entrypoint");
  for (const [role, service] of [["gateway", gateway], ["worker", worker]]) {
    assert.equal(service.environment.EDUGRADE_AI_GRADING_ENABLED, enabled, `Compose did not forward AI grading mode to ${role}`);
    assert.ok(!Object.hasOwn(service.environment, "EDUGRADE_NATIVE_SUBJECTIVE_QUEUE"), `Compose kept the retired queue switch on ${role}`);
  }
}
console.log("Native subjective grading Compose mode and shared image verified.");
