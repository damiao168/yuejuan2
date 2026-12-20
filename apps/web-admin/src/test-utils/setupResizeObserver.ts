// jsdom 不计算布局，Ant Design 仍会注册尺寸监听。需要模拟尺寸变化的测试可以覆盖此桩。
if (typeof window !== "undefined" && typeof globalThis.ResizeObserver === "undefined") {
  Object.defineProperty(globalThis, "ResizeObserver", {
    configurable: true,
    writable: true,
    value: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  });
}
