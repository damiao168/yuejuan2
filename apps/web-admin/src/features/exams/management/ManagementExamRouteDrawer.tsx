import { useEffect, useLayoutEffect, useRef, type KeyboardEvent } from "react";
import { Drawer, type DrawerProps } from "antd";
import { usePageInteractive } from "../../../components/common/pageReadiness";
import "./management-exam-route-drawer.css";

interface ManagementExamRouteDrawerProps extends Pick<DrawerProps, "title" | "width" | "open" | "onClose" | "children" | "extra"> {
  returnFocus: () => void;
  onFirstOpen?: () => void;
}

function wrapTab(event: KeyboardEvent<HTMLDivElement>) {
  if (event.key !== "Tab" || event.defaultPrevented) return;
  // body 末尾的 portal 没有下一个页面控件。主动循环边界，避免 Tab 进入浏览器工具栏。
  const stops = Array.from(event.currentTarget.querySelectorAll<HTMLElement>("a[href], button, input, select, textarea, [tabindex]"))
    .filter(element => element.tabIndex >= 0 && !element.matches(":disabled") && element.getClientRects().length && getComputedStyle(element).visibility === "visible");
  const first = stops[0];
  const last = stops[stops.length - 1];
  if (!first || !last || event.target !== (event.shiftKey ? first : last)) return;
  event.preventDefault();
  (event.shiftKey ? last : first).focus({ preventScroll: true });
}

export function ManagementExamRouteDrawer({ open, onClose, returnFocus, onFirstOpen, ...props }: Readonly<ManagementExamRouteDrawerProps>) {
  const interactive = usePageInteractive();
  const lastFocused = useRef<HTMLElement>(null);
  const hasOpened = useRef(false);
  const wasPresented = useRef(false);
  const content = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    // 用户可以在入场动效结束前关闭。只要实际显示过，正常关闭就要归还焦点。
    if (open && interactive) wasPresented.current = true;
  }, [interactive, open]);

  const finishClose = () => {
    if (!wasPresented.current) return;
    wasPresented.current = false;
    hasOpened.current = false;
    lastFocused.current = null;
    const focused = document.activeElement;
    if (interactive && (focused === document.body || content.current?.closest(".ant-drawer")?.contains(focused))) returnFocus();
  };

  useEffect(() => {
    // 入场未完成就关闭时 Ant 会直接销毁抽屉。此时以及暂存中关闭都可能没有离场回调。
    if (!open && (!interactive || !hasOpened.current)) finishClose();
  });

  // 暂存立即关遮罩并跳过离场动画，避免已隐藏的抽屉继续占用 Escape。
  const pausedPresentation = interactive ? {} : {
    rootStyle: { display: "none" },
    motion: { motionName: "" }
  };

  return <Drawer {...props} {...pausedPresentation}
    rootClassName="management-exam-route-drawer"
    open={Boolean(open) && interactive}
    mask={interactive}
    keyboard={interactive}
    destroyOnHidden={!open}
    focusable={{ focusTriggerAfterClose: false }}
    onClose={interactive ? onClose : undefined}
    drawerRender={(node) => <div ref={content} style={{ display: "contents" }} onKeyDown={wrapTab} onFocusCapture={(event) => {
      if (interactive && event.target instanceof HTMLElement && event.currentTarget.contains(event.target)) {
        lastFocused.current = event.target;
      }
    }}>{node}</div>}
    afterOpenChange={(shown) => {
      if (shown && interactive && open) {
        if (!hasOpened.current) onFirstOpen?.();
        else {
          // Ant 每次从暂存恢复都会重新打开。只在焦点仍归本抽屉时恢复原控件。
          const focused = document.activeElement;
          const drawerRoot = content.current?.closest(".ant-drawer");
          if (lastFocused.current?.isConnected && (focused === document.body || drawerRoot?.contains(focused))) {
            lastFocused.current.focus({ preventScroll: true });
          }
        }
        hasOpened.current = true;
      } else if (!shown && !open) finishClose();
    }}
  />;
}
