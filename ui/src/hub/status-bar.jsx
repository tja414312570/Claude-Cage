import React, { useEffect, useRef, useState } from "react";
import { AppWindow as AppWindowIcon, ArrowDown, ArrowUp, BellRing, Cpu, HardDrive, Layers, MemoryStick, Network } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { useWindowVisibility } from "../window-visibility";
import { formatBytes } from "../instances-model.mjs";
import { hubApi } from "./api.mjs";
import { openAppPage, openAppWindow } from "./apps";
import { backgroundRuns, removeBackgroundRun } from "./app-background.mjs";
import { listMinimizedModals, pendingTrayEventName, restoreModal } from "./pending-tray.mjs";
import { isDesktopHost } from "./runtime-env.mjs";

export function HubStatusBar() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [summary, setSummary] = useState(null);
  const [rates, setRates] = useState(null);
  const [clock, setClock] = useState(() => new Date());
  const previous = useRef(null);
  // Runs sent to the background: one icon each, with the run's live state.
  const [background, setBackground] = useState(() => backgroundRuns());
  const [runStates, setRunStates] = useState({});
  const [statusItems, setStatusItems] = useState([]);
  const [minimizedModals, setMinimizedModals] = useState(() => listMinimizedModals());
  const appsRef = useRef([]);
  const surfacedQuestions = useRef(new Set());
  useEffect(() => {
    let cancelled = false;
    const loadStatusItems = async () => {
      try {
        const [d, list] = await Promise.all([
          hubApi("/apps/status-bar"),
          hubApi("/apps").catch(() => null),
        ]);
        if (!cancelled) {
          setStatusItems(d.items || []);
          if (Array.isArray(list?.apps)) appsRef.current = list.apps;
        }
      } catch {
        /* Keep existing status-bar items on transient fetch errors. */
      }
    };
    if (visible) loadStatusItems();
    window.addEventListener("cage-app-menus-change", loadStatusItems);
    return () => {
      cancelled = true;
      window.removeEventListener("cage-app-menus-change", loadStatusItems);
    };
  }, [visible]);
  useEffect(() => {
    const sync = () => setBackground(backgroundRuns());
    const syncTray = () => setMinimizedModals(listMinimizedModals());
    const trayEv = pendingTrayEventName();
    window.addEventListener("cage-app-background-change", sync);
    window.addEventListener(trayEv, syncTray);
    window.addEventListener("storage", sync);
    return () => {
      window.removeEventListener("cage-app-background-change", sync);
      window.removeEventListener(trayEv, syncTray);
      window.removeEventListener("storage", sync);
    };
  }, []);
  useEffect(() => {
    if (!visible) return undefined;
    let stopped = false, timer;
    const load = async () => {
      try {
        const d = await hubApi("/apps/runs");
        if (stopped) return;
        const map = {};
        for (const r of d.runs || []) map[r.id] = r;
        if (background.length > 0) {
          setRunStates(map);
          for (const entry of background) if (!map[entry.runId]) removeBackgroundRun(entry.runId);
        }
        // Auto-raise native AppWindow when an active run awaits user input/AI choices, without forcing TopMost.
        if (isDesktopHost()) {
          for (const r of d.runs || []) {
            if (r.state !== "running" || !r.question) continue;
            const qKey = `${r.id}:${r.question.title || ""}:${r.question.message || ""}`;
            if (surfacedQuestions.current.has(qKey)) continue;
            surfacedQuestions.current.add(qKey);
            let meta = appsRef.current.find(a => a.name === r.app);
            if (!meta) {
              const refreshed = await hubApi("/apps").catch(() => null);
              if (Array.isArray(refreshed?.apps)) {
                appsRef.current = refreshed.apps;
                meta = appsRef.current.find(a => a.name === r.app);
              }
            }
            const launch = meta?.entries?.launch || meta?.launch;
            if (launch?.page) {
              openAppPage(
                meta || { name: r.app, title: r.app_title },
                launch,
              ).catch(() => {});
            } else {
              openAppWindow(
                meta || { name: r.app, title: r.app_title },
                { id: r.action },
                r.id,
              ).catch(() => {});
            }
          }
        }
      } catch {
        /* The footer is informational; the next poll retries. */
      }
      if (!stopped) timer = setTimeout(load, 2500);
    };
    load();
    return () => { stopped = true; clearTimeout(timer); };
  }, [visible, background]);
  const openBackground = async entry => {
    try {
      const meta = appsRef.current.find(a => a.name === entry.app);
      await openAppWindow(meta || { name: entry.app, title: entry.title }, { id: entry.action, window: entry.window }, entry.runId);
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
    let stopped = false, timer;
    const load = async () => {
      try {
        const next = await hubApi("/hub/summary");
        if (stopped) return;
        const now = Date.parse(next.proxy_sampled_at);
        if (previous.current && now > previous.current.at) {
          const seconds = Math.max((now - previous.current.at) / 1000, 0.5);
          setRates({
            upload: Math.max(0, (next.proxy_upload_total - previous.current.upload) / seconds),
            download: Math.max(0, (next.proxy_download_total - previous.current.download) / seconds),
          });
        }
        if (Number.isFinite(now) && (!previous.current || now > previous.current.at))
          previous.current = { at: now, upload: next.proxy_upload_total, download: next.proxy_download_total };
        setSummary(next);
      } catch {
        /* The footer is informational; the page has its own error banner. */
      }
      if (!stopped) timer = setTimeout(load, 3000);
    };
    load();
    return () => { stopped = true; clearInterval(timer); };
  }, [visible]);

  const ram = summary ? `${formatBytes(summary.instances_ram_bytes)} / ${formatBytes(summary.host_ram_bytes)}` : "—";
  const disk = summary ? formatBytes(summary.instances_disk_bytes) : "—";
  const volume = summary?.disk_total_bytes ? `${formatBytes(summary.disk_free_bytes)} / ${formatBytes(summary.disk_total_bytes)}` : "—";
  const cpu = summary ? `${Number(summary.instances_cpu_percent || 0).toFixed(0)}% · ${summary.host_cpus}` : "—";
  return (
    <footer className="hub-status-bar" role="status" aria-live="polite">
      <span className={`hub-dot ${summary?.proxy_running ? "running" : "stopped"}`} aria-hidden="true" />
      <span className="hub-status-primary"><Network size={13} aria-hidden="true" />{tr("代理核心")} · {summary?.proxy_state_known ? tr(summary.proxy_running ? "运行中" : "已停止") : "—"}</span>
      <span title={tr("实例管理")}><Layers size={13} aria-hidden="true" />Instances {summary?.instances_total ?? "—"} · {summary?.instances_running ?? "—"}</span>
      <span title={ram}><MemoryStick size={13} aria-hidden="true" />RAM {ram}</span>
      <span title={volume}><HardDrive size={13} aria-hidden="true" />Disk {disk} · {volume}</span>
      <span><Cpu size={13} aria-hidden="true" />CPU {cpu}</span>
      <span className="hub-status-network"><ArrowUp size={12} aria-hidden="true" />{rates ? `${formatBytes(rates.upload)}/s` : "—"} <ArrowDown size={12} aria-hidden="true" />{rates ? `${formatBytes(rates.download)}/s` : "—"}</span>
      {statusItems.map(item => (
        <button
          key={`${item.app}:${item.id}`}
          type="button"
          className="hub-status-app registered"
          title={`${item.app_title} · ${item.title}`}
          onClick={() => {
            const meta = appsRef.current.find(a => a.name === item.app);
            if (item.page) openAppPage(meta || { name: item.app, title: item.app_title }, { page: item.page, title: item.title, width: item.width, height: item.height }).catch(() => {});
            else openAppWindow(meta || { name: item.app, title: item.app_title }, { id: item.action }).catch(() => {});
          }}
        >
          {item.icon_url ? <img className="hub-status-app-icon" src={item.icon_url} alt="" aria-hidden="true" /> : <AppWindowIcon size={13} aria-hidden="true" />}{item.title}
        </button>
      ))}
      {background.map(entry => {
        const [state, label] = backgroundState(entry);
        return (
          <button key={entry.runId} type="button" className={`hub-status-app ${state}`} onClick={() => openBackground(entry)}
            title={`${entry.title} · ${entry.actionTitle} · ${label}`}>
            <AppWindowIcon size={13} aria-hidden="true" />{label}
          </button>
        );
      })}
      {minimizedModals.map(item => (
        <button
          key={item.id}
          type="button"
          className="hub-status-app waiting"
          title={`${tr("点击恢复弹窗")}：${item.label || item.title}`}
          onClick={() => restoreModal(item.kind, item.key)}
        >
          <BellRing size={13} aria-hidden="true" />{tr("待处理")} · {item.title || tr("请求")}
        </button>
      ))}
      <span className="hub-status-clock">{clock.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })}</span>
    </footer>
  );
}
