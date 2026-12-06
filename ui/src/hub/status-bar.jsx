import React, { useEffect, useRef, useState } from "react";
import { AppWindow as AppWindowIcon, ArrowDown, ArrowUp, Cpu, HardDrive, Layers, MemoryStick, Network } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { useWindowVisibility } from "../window-visibility";
import { formatBytes } from "../instances-model.mjs";
import { hubApi } from "./api.mjs";
import { openAppWindow } from "./apps";
import { backgroundRuns, removeBackgroundRun } from "./app-background.mjs";

export function HubStatusBar() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [summary, setSummary] = useState(null);
  const [rates, setRates] = useState({ upload: 0, download: 0 });
  const [clock, setClock] = useState(() => new Date());
  const previous = useRef(null);
  // Runs sent to the background: one icon each, with the run's live state.
  const [background, setBackground] = useState(() => backgroundRuns());
  const [runStates, setRunStates] = useState({});
  useEffect(() => {
    const sync = () => setBackground(backgroundRuns());
    window.addEventListener("cage-app-background-change", sync);
    window.addEventListener("storage", sync);
    return () => {
      window.removeEventListener("cage-app-background-change", sync);
      window.removeEventListener("storage", sync);
    };
  }, []);
  useEffect(() => {
    if (!visible || background.length === 0) return undefined;
    let stopped = false, timer;
    const load = async () => {
      try {
        const d = await hubApi("/apps/runs");
        if (stopped) return;
        const map = {};
        for (const r of d.runs || []) map[r.id] = r;
        setRunStates(map);
        // An entry whose run no longer exists has nothing left to show.
        for (const entry of background) if (!map[entry.runId]) removeBackgroundRun(entry.runId);
      } catch {
        /* The footer is informational; the next poll retries. */
      }
      if (!stopped) timer = setTimeout(load, 3000);
    };
    load();
    return () => { stopped = true; clearTimeout(timer); };
  }, [visible, background]);
  const openBackground = async entry => {
    try {
      await openAppWindow({ name: entry.app, title: entry.title }, { id: entry.action, window: entry.window }, entry.runId);
      removeBackgroundRun(entry.runId);
    } catch {
      /* The entry stays so the person can try again. */
    }
  };
  const backgroundState = entry => {
    const run = runStates[entry.runId];
    if (!run) return ["loading", tr("正在读取…")];
    if (run.state === "running") return run.question ? ["waiting", tr("等待任务")] : ["running", tr("运行中")];
    if (run.state === "succeeded") return ["succeeded", tr("成功")];
    return ["failed", tr("失败")];
  };

  useEffect(() => {
    const timer = setInterval(() => setClock(new Date()), 1000);
    return () => clearInterval(timer);
  }, []);
  useEffect(() => {
    if (!visible) return undefined;
    let stopped = false;
    const load = async () => {
      try {
        const next = await hubApi("/hub/summary");
        if (stopped) return;
        const now = Date.now();
        if (previous.current) {
          const seconds = Math.max((now - previous.current.at) / 1000, 0.5);
          setRates({
            upload: Math.max(0, (next.proxy_upload_total - previous.current.upload) / seconds),
            download: Math.max(0, (next.proxy_download_total - previous.current.download) / seconds),
          });
        }
        previous.current = { at: now, upload: next.proxy_upload_total, download: next.proxy_download_total };
        setSummary(next);
      } catch {
        /* The footer is informational; the page has its own error banner. */
      }
    };
    load();
    const timer = setInterval(load, 3000);
    return () => { stopped = true; clearInterval(timer); };
  }, [visible]);

  const ram = summary ? `${formatBytes(summary.instances_ram_bytes)} / ${formatBytes(summary.host_ram_bytes)}` : "—";
  const disk = summary ? `${formatBytes(summary.instances_disk_bytes)} / ${formatBytes(summary.instances_disk_bytes + summary.disk_free_bytes)}` : "—";
  const cpu = summary ? `${Number(summary.instances_cpu_percent || 0).toFixed(0)}% · ${summary.host_cpus}` : "—";
  return (
    <footer className="hub-status-bar" role="status" aria-live="polite">
      <span className={`hub-dot ${summary?.proxy_running ? "running" : "stopped"}`} aria-hidden="true" />
      <span className="hub-status-primary"><Network size={13} aria-hidden="true" />{tr("代理核心")} · {summary?.proxy_running ? tr("运行中") : tr("已停止")}</span>
      <span title={tr("实例管理")}><Layers size={13} aria-hidden="true" />Instances {summary?.instances_total ?? "—"} · {summary?.instances_running ?? "—"}</span>
      <span title={ram}><MemoryStick size={13} aria-hidden="true" />RAM {ram}</span>
      <span title={disk}><HardDrive size={13} aria-hidden="true" />Disk {disk}</span>
      <span><Cpu size={13} aria-hidden="true" />CPU {cpu}</span>
      <span className="hub-status-network"><ArrowUp size={12} aria-hidden="true" />{formatBytes(rates.upload)}/s <ArrowDown size={12} aria-hidden="true" />{formatBytes(rates.download)}/s</span>
      {background.map(entry => {
        const [state, label] = backgroundState(entry);
        return (
          <button key={entry.runId} type="button" className={`hub-status-app ${state}`} onClick={() => openBackground(entry)}
            title={`${entry.title} · ${entry.actionTitle} · ${label}`}>
            <AppWindowIcon size={13} aria-hidden="true" />{label}
          </button>
        );
      })}
      <span className="hub-status-clock">{clock.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })}</span>
    </footer>
  );
}
