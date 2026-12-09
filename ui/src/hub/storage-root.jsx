import { useState } from "react";
import { FolderOpen, LoaderCircle } from "lucide-react";
import { hubApi } from "./api.mjs";
import { nativeBridge } from "./runtime-env.mjs";

export function StorageRootEditor({ currentRoot = "", allowMove = true, tr, onStatus, onError, onCancel }) {
  const [path, setPath] = useState(currentRoot || "");
  const [busy, setBusy] = useState("");
  const hasNativePicker = Boolean(nativeBridge()?.postMessage);

  const browse = async () => {
    onError?.("");
    try {
      const native = nativeBridge();
      if (!native?.postMessage) return;
      const picked = await native.postMessage({
        action: "pickDirectory",
        description: tr("选择存储目录"),
      });
      if (picked && !picked.canceled && picked.path) {
        setPath(picked.path);
      }
    } catch (e) {
      onError?.(e.message);
    }
  };

  const apply = async action => {
    const clean = path.trim();
    if (!clean) {
      onError?.(tr("请输入存储目录路径"));
      return;
    }
    onError?.("");
    onStatus?.("");
    setBusy(action);
    try {
      const native = nativeBridge();
      const desktop = Boolean(native?.postMessage);
      const reply = await hubApi("/hub/storage", { action, root: clean, desktop });
      if (reply.unchanged) {
        onStatus?.(tr("当前已使用该存储目录。"));
        setBusy("");
        onCancel?.();
        return;
      }
      onStatus?.(tr("存储目录已切换为 {0}，正在重启管理中心…", reply.root));
      if (desktop) {
        try {
          await native.postMessage({ action: "switchStorageRoot", root: reply.root });
          return;
        } catch (nativeErr) {
          if (!String(nativeErr?.message || "").includes("未知")) throw nativeErr;
        }
      }
      setTimeout(() => window.location.reload(), 1600);
    } catch (e) {
      onError?.(e.message);
      setBusy("");
    }
  };

  return (
    <div className="sys-storage-editor">
      <div className="sys-storage-input-row">
        <input
          type="text"
          value={path}
          disabled={!!busy}
          onChange={e => setPath(e.target.value)}
          placeholder={tr("输入绝对目录路径，例如 D:\\CageData")}
          aria-label={tr("新存储位置")}
        />
        {hasNativePicker && (
          <button className="quiet-button" type="button" disabled={!!busy} onClick={browse}>
            <FolderOpen size={14} />{tr("浏览…")}
          </button>
        )}
      </div>
      <p className="field-help">
        {allowMove
          ? tr("迁移会先校验所有实例已停止，再复制数据到新目录；如果目标目录已有数据，可直接切换过去。")
          : tr("选择一个新目录或已有 Cage 数据目录，确认后会重启管理中心并加载该目录。")}
      </p>
      <div className="hub-actions">
        {allowMove && (
          <button className="primary" type="button" disabled={!!busy || !path.trim()} onClick={() => apply("move")}>
            {busy === "move" && <LoaderCircle size={14} className="spin" />}
            {tr("迁移数据并切换")}
          </button>
        )}
        <button className={allowMove ? "quiet-button" : "primary"} type="button" disabled={!!busy || !path.trim()} onClick={() => apply("switch")}>
          {busy === "switch" && <LoaderCircle size={14} className="spin" />}
          {tr("直接切换到此目录")}
        </button>
        {onCancel && (
          <button className="quiet-button" type="button" disabled={!!busy} onClick={onCancel}>
            {tr("取消")}
          </button>
        )}
      </div>
    </div>
  );
}
