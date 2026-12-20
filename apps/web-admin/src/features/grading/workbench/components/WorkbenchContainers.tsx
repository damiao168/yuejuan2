import type { ReactNode } from "react";
import { ConfigProvider, Drawer, type ThemeConfig } from "antd";
import managementStyles from "../grading-management.module.css";

type ContainerProps = { managed: boolean; open: boolean; onClose: () => void; children: ReactNode };

const taskRailTheme: ThemeConfig = {
  components: {
    // 筛选提示和分派状态都必须在任务抽屉的浅色背景上清晰可读。
    Select: { colorTextPlaceholder: "#667085" },
    Tag: { colorInfo: "#006d75" }
  }
};

export function TaskRailContainer({ managed, open, onClose, children }: ContainerProps) {
  if (managed) return <>{children}</>;
  // 关闭教师任务抽屉仍保留内部状态，避免已打开的独立重评或筛选被重置。
  return <ConfigProvider theme={taskRailTheme}>
    <Drawer title="阅卷任务" open={open} width={420} onClose={onClose} destroyOnHidden={false} className="grading-task-drawer" styles={{ body: { padding: 0 } }}>{children}</Drawer>
  </ConfigProvider>;
}

export function TaskContentContainer({ managed, open, onClose, children }: ContainerProps) {
  if (!managed) return <>{children}</>;
  // 快捷键用固定类名识别抽屉；模块类只用于布局。
  return <Drawer title="答卷详情" open={open} width="min(1440px, 96vw)" onClose={onClose} destroyOnHidden className={`grading-inspection-drawer ${managementStyles.inspectionDrawer}`}>{open ? children : null}</Drawer>;
}
