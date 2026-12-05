import React, { useCallback, useEffect, useState } from "react";
import { Ban, CheckCircle2, CircleAlert, Clock3, LoaderCircle, RefreshCw, XCircle } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";

const stateMeta = {
  queued: { icon: Clock3, className: "queued" },
  running: { icon: LoaderCircle, className: "running" },
  succeeded: { icon: CheckCircle2, className: "succeeded" },
  failed: { icon: XCircle, className: "failed" },
  cancelled: { icon: Ban, className: "cancelled" },
  interrupted: { icon: CircleAlert, className: "interrupted" },
};

const kindLabels = {
  start: "启动",
  stop: "停止",
  restart: "重启",
  clone: "复制",
  delete: "删除",
};

function moment(value) {
  return value ? new Date(value).toLocaleString() : "";
}

function duration(op) {
  if (!op.started_at) return "";
  const end = op.finished_at ? new Date(op.finished_at) : new Date();
  const seconds = Math.max(0, Math.round((end - new Date(op.started_at)) / 1000));
  if (seconds < 60) return `${seconds}s`;
  return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

export function OperationsPage() {
  const tr = useTranslation();
  const [operations, setOperations] = useState(null), [error, setError] = useState(""), [busy, setBusy] = useState("");

  const load = useCallback(async () => {
    try {
      const reply = await hubApi("/v1/operations");
      setOperations(reply.operations || []);
      setError("");
    } catch (e) {
      setError(e.message);
    }
  }, []);

  useEffect(() => {
    let live = true, timer;
    const run = async () => {
      if (!live) return;
      await load();
      if (live) timer = setTimeout(run, 2000);
    };
    run();
    return () => { live = false; clearTimeout(timer); };
  }, [load]);

  const cancel = async id => {
    setBusy(id);
    try {
      await hubApi(`/v1/operations/${id}/cancel`, {});
      await load();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="hub-panel">
      <section className="hub-intro">
        <p className="field-help">{tr("启动、停止、重启、复制和删除都会生成一个持久化操作。全局管理重启后，未完成的操作会标记为“已中断”。")}</p>
        <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
      </section>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {operations === null && !error && <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取操作…")}</p>}
      {operations?.length === 0 && <p className="field-help">{tr("还没有操作。启动、停止或复制实例后会出现在这里。")}</p>}
      {operations && operations.length > 0 && (
        <ul className="hub-list">
          {operations.map(op => {
            const meta = stateMeta[op.state] || stateMeta.failed, Icon = meta.icon;
            return (
              <li className="hub-item hub-operation" key={op.id}>
                <div className="hub-item-main">
                  <span className={`hub-op-icon ${meta.className}`} aria-hidden="true"><Icon size={17} className={op.running ? "spin" : undefined} /></span>
                  <div className="hub-item-info">
                    <strong>{tr(kindLabels[op.kind] || op.kind)} {op.instance_name ? `· ${op.instance_name}` : ""}</strong>
                    <span className="hub-meta">
                      {tr(meta.className === "succeeded" ? "已完成" : meta.className === "failed" ? "失败" : meta.className === "running" ? "进行中" : meta.className === "queued" ? "排队中" : meta.className === "cancelled" ? "已取消" : "已中断")}
                      {op.message ? ` · ${localizeBackendMessage(op.message, tr)}` : ""}
                      {op.started_at ? ` · ${moment(op.started_at)} · ${duration(op)}` : ""}
                    </span>
                    <span className="hub-op-id">{op.id}</span>
                    {op.error && <span className="hub-warning">{localizeBackendMessage(op.error, tr)}</span>}
                  </div>
                  <div className="hub-actions">
                    {op.running && <button className="quiet-button" disabled={busy === op.id || op.cancel_requested} onClick={() => cancel(op.id)}><Ban size={14} />{tr(op.cancel_requested ? "正在取消…" : "取消")}</button>}
                  </div>
                </div>
                {op.output && (
                  <details className="hub-op-output">
                    <summary>{tr("查看最后输出")}</summary>
                    <pre>{op.output}</pre>
                  </details>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
