import { createContext, useContext, useLayoutEffect } from "react";

export interface PageReadiness {
  registerLoading: () => () => void;
}

export const PageReadinessContext = createContext<PageReadiness | null>(null);
export const PageVisibilityContext = createContext(true);
export const PageInteractivityContext = createContext(true);

/** 候选页已挂载但尚未展示时，自动打开的 body 浮层也必须保持关闭。 */
export function usePageVisible() {
  return useContext(PageVisibilityContext);
}

/** 旧页暂存时仍可见，挂在 body 的浮层也要随旧页暂停交互。 */
export function usePageInteractive() {
  return useContext(PageInteractivityContext);
}

/** 仅在显式提供 PageReadiness 的边界中登记等待。路由以模块提交为准，页面取数独立展示。 */
export function usePageLoading(loading = true) {
  const readiness = useContext(PageReadinessContext);
  useLayoutEffect(() => loading ? readiness?.registerLoading() : undefined, [readiness, loading]);
}
