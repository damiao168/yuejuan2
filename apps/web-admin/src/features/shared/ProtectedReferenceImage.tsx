import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { getBusinessCommandSession } from "../../api/businessCommand";
import type { ReferenceRole } from "../../api/referenceMaterials";
import styles from "./protected-reference-image.module.css";

export const referenceRoleLabel = (role: ReferenceRole) => role === "question_diagram" ? "题目图" : "参考解答图";

function subscribeSession(notify: () => void): () => void {
  window.addEventListener("business-command-scope-changed", notify);
  return () => window.removeEventListener("business-command-scope-changed", notify);
}

export function useReferenceSession() {
  return useSyncExternalStore(subscribeSession, getBusinessCommandSession, getBusinessCommandSession);
}

// Blob URL 归当前会话和资源拥有。切换账号或题目后丢弃迟到图片，卸载时释放 URL。
export function ProtectedReferenceImage({ load, identity, alt, onReadyChange }: Readonly<{
  load: () => Promise<{ blob: Blob }>;
  identity: string;
  alt: string;
  onReadyChange?: (ready: boolean) => void;
}>) {
  const [image, setImage] = useState<{ url: string; identity: string; session: ReturnType<typeof getBusinessCommandSession> } | null>(null);
  const [error, setError] = useState("");
  const current = useRef(identity);
  current.current = identity;
  // 父组件重绘产生的新闭包不应触发同一图片的重复加载。
  const loadImage = useRef(load);
  loadImage.current = load;
  const notifyReady = useRef(onReadyChange);
  notifyReady.current = onReadyChange;
  const session = useReferenceSession();

  useEffect(() => {
    let disposed = false;
    let objectUrl = "";
    setImage(null);
    setError("");
    notifyReady.current?.(false);
    void loadImage.current().then(file => {
      if (disposed || current.current !== identity || getBusinessCommandSession() !== session) return;
      objectUrl = URL.createObjectURL(file.blob);
      setImage({ url: objectUrl, identity, session });
    }).catch(() => {
      if (!disposed && current.current === identity && getBusinessCommandSession() === session) {
        setError("图片暂不可用，请重新核对材料。");
      }
    });
    return () => {
      disposed = true;
      notifyReady.current?.(false);
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [identity, session]);

  if (error) return <p role="alert">{error}</p>;
  if (image?.identity !== identity || image.session !== session) return <p>正在读取图片…</p>;
  return <img
    className={styles.image}
    src={image.url}
    alt={alt}
    onLoad={() => {
      if (current.current === identity && getBusinessCommandSession() === session) notifyReady.current?.(true);
    }}
    onError={() => {
      if (current.current === identity && getBusinessCommandSession() === session) {
        notifyReady.current?.(false);
        setError("图片暂不可用，请重新核对材料。");
      }
    }}
  />;
}
