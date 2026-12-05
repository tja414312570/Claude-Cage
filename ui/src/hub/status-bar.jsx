import React, { useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Cpu, HardDrive, Layers, MemoryStick, Network } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { useWindowVisibility } from "../window-visibility";
import { formatBytes } from "../instances-model.mjs";
import { hubApi } from "./api.mjs";

export function HubStatusBar() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [summary, setSummary] = useState(null);
  const [rates, setRates] = useState({ upload: 0, download: 0 });
  const [clock, setClock] = useState(() => new Date());
  const previous = useRef(null);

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
      <span className="hub-status-clock">{clock.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })}</span>
    </footer>
  );
}
