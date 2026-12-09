import React, { useCallback, useEffect, useRef, useState } from "react";
import { LoaderCircle, Network, Plus, RefreshCw, Search, Server, Upload } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { useWindowVisibility } from "../window-visibility";
import { buildProxyGroupUsage, canBatchSelect, canDeleteInstance, copyName, exitOf, filterBatchProxies, filterInstances, formatBytes, instanceCountryCode, instanceLabels, instanceState, nextInstanceName, parseTagsInput, pollDelay, sortInstances, suggestedProxy } from "../instances-model.mjs";
import { cloneInstanceConfig as clone, presetFeatures } from "../instance-config.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hostClientMode } from "./runtime-env.mjs";
import { openAsyncUrlInNewTab, openUrlInNewTab } from "./window-open.mjs";
import {
  ensureProxyExitStatus,
  fetchInstanceApps,
  fetchInstanceDefaults,
  fetchInstanceNetwork,
  fetchInstanceSettingsLease,
  fetchInstancesOverview,
  importInstancePackage,
  openInstanceSettingsWindow,
  postInstances,
  releaseInstanceSettingsLease,
  runInstanceNetworkCheck,
  saveViewMode,
  sendInstanceCommand,
  storedViewMode,
  updateInstanceNetwork,
  waitInstanceOperation,
} from "./instances-api.mjs";
import { BatchCreateInstanceForm, CreateConfigModal, CreateInstanceForm, GroupSuggestionsDatalist, ImportInstanceForm } from "./instances-forms.jsx";
import { InstanceList, InstancesBatchBar, InstancesFilterBar } from "./instances-list.jsx";

export function InstancesPage({ onProxies, active = true }) {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [items, setItems] = useState(null), [proxies, setProxies] = useState([]);
  const [baseVersions, setBaseVersions] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState(""), [sending, setSending] = useState(false);
  const [listError, setListError] = useState("");
  const [openingId, setOpeningId] = useState("");
  const [openReady, setOpenReady] = useState(null);
  const [filterName, setFilterName] = useState(""), [filterProxy, setFilterProxy] = useState(""), [filterCountry, setFilterCountry] = useState(""), [filterStatus, setFilterStatus] = useState("");
  const [filterGroup, setFilterGroup] = useState(""), [filterTag, setFilterTag] = useState("");
  const [batchGroup, setBatchGroup] = useState(""), [batchTags, setBatchTags] = useState("");
  const [sortOrder, setSortOrder] = useState("");
  const [viewMode, setViewMode] = useState(storedViewMode);
  const [createMode, setCreateMode] = useState("");
  const [newName, setNewName] = useState(""), [newProxy, setNewProxy] = useState("");
  const [newBase, setNewBase] = useState("");
  const [newGroup, setNewGroup] = useState(""), [newTags, setNewTags] = useState("");
  const [batchProxies, setBatchProxies] = useState([]);
  const [batchCount, setBatchCount] = useState("1"), [batchPrefix, setBatchPrefix] = useState("cage");
  const [batchBase, setBatchBase] = useState("");
  const [batchCreateGroup, setBatchCreateGroup] = useState(""), [batchCreateTags, setBatchCreateTags] = useState("");
  const [importingOpen, setImportingOpen] = useState(false), [importing, setImporting] = useState(false);
  const [importFile, setImportFile] = useState(null), [importName, setImportName] = useState(""), [importProxy, setImportProxy] = useState("");
  const [selectedInstances, setSelectedInstances] = useState(new Set());
  const [batchDeleteConfirm, setBatchDeleteConfirm] = useState(false);
  const [batchDeleteProgress, setBatchDeleteProgress] = useState("");
  const [proxyQuery, setProxyQuery] = useState("");
  const [proxyCountries, setProxyCountries] = useState([]);
  const [verifiedOnly, setVerifiedOnly] = useState(false);
  const [unusedOnly, setUnusedOnly] = useState(false);
  const [uniqueExitIP, setUniqueExitIP] = useState(false);
  const [exitInfo, setExitInfo] = useState({});
  const [verifying, setVerifying] = useState(false);
  const [verifyProgress, setVerifyProgress] = useState({ done: 0, total: 0 });
  const [coreRunning, setCoreRunning] = useState(false);
  const [ensuringCount, setEnsuringCount] = useState(0);
  const ensuringRef = useRef(new Set());
  const [batchActionProgress, setBatchActionProgress] = useState("");
  const [createConfig, setCreateConfig] = useState(null);
  const [configDefaults, setConfigDefaults] = useState(null);
  const [configDraft, setConfigDraft] = useState(null);
  const [configApplying, setConfigApplying] = useState(false);
  const [networkId, setNetworkId] = useState("");
  const [network, setNetwork] = useState(null);
  const [networkError, setNetworkError] = useState("");
  const [networkChecking, setNetworkChecking] = useState(false);
  const [networkRates, setNetworkRates] = useState({ up: 0, down: 0 });
  const [dnsDraft, setDnsDraft] = useState(""), [dnsSaving, setDnsSaving] = useState(false);
  const [portDraft, setPortDraft] = useState([]), [portSaving, setPortSaving] = useState(false);
  const [appsPanelId, setAppsPanelId] = useState("");
  const [appsData, setAppsData] = useState(null);
  const [appsLoading, setAppsLoading] = useState(false);
  const [appsError, setAppsError] = useState("");
  const [desktopView, setDesktopView] = useState(null);
  const [form, setForm] = useState(null);
  const latest = useRef([]), inflight = useRef(false), mounted = useRef(true);
  const traffic = useRef(null);

  useEffect(() => {
    saveViewMode(viewMode);
  }, [viewMode]);

  useEffect(() => {
    setSelectedInstances(current => (current.size === 0 ? current : new Set()));
    setBatchDeleteConfirm(false);
  }, [filterName, filterProxy, filterCountry, filterStatus, filterGroup, filterTag]);

  const ensureProxyExit = useCallback(async (proxy, force = false) => {
    if (!proxy || proxy.problem || ensuringRef.current.has(proxy.id)) return;
    const state = proxy.exit?.state;
    if (!force && state && state !== "missing" && state !== "stale") return;
    ensuringRef.current.add(proxy.id);
    setEnsuringCount(count => count + 1);
    try {
      const info = force
        ? { state: "fresh", verification: await ensureProxyExitStatus(proxy.id, true) }
        : await ensureProxyExitStatus(proxy.id, false);
      if (mounted.current) setExitInfo(current => ({ ...current, [proxy.id]: info }));
    } catch (e) {
      if (mounted.current) setExitInfo(current => ({
        ...current,
        [proxy.id]: { state: "failed", reason: e.message, verification: current[proxy.id]?.verification || proxy.exit?.verification },
      }));
    } finally {
      ensuringRef.current.delete(proxy.id);
      if (mounted.current) setEnsuringCount(count => count - 1);
    }
  }, []);

  const load = useCallback(async () => {
    if (inflight.current) return;
    inflight.current = true;
    try {
      const [list, status, base] = await fetchInstancesOverview();
      if (!mounted.current) return;
      latest.current = list.instances || [];
      setItems(latest.current);
      setProxies(status.proxies || []);
      setCoreRunning(Boolean(status.running));
      setBaseVersions((base.versions || []).filter(version => version.ready));
      setListError("");
      if (status.running) {
        const bound = new Set(latest.current.map(item => item.proxy).filter(Boolean));
        for (const proxy of status.proxies || []) {
          if (bound.has(proxy.id)) void ensureProxyExit(proxy);
        }
      }
    } catch (e) {
      if (mounted.current) setListError(tr("无法读取实例列表：{0}", e.message));
    } finally {
      inflight.current = false;
    }
  }, [tr, ensureProxyExit]);

  useEffect(() => () => { mounted.current = false; }, []);
  useEffect(() => {
    if (!visible || !active) return undefined;
    let stopped = false, timer;
    const tick = async () => {
      await load();
      if (!stopped) timer = setTimeout(tick, pollDelay(latest.current, true));
    };
    tick();
    return () => { stopped = true; clearTimeout(timer); };
  }, [visible, active, load]);
  useEffect(() => {
    const available = proxies.some(proxy => proxy.id === newProxy && !proxy.problem);
    if (createMode === "single" && !available && proxies.length) setNewProxy(suggestedProxy(proxies));
  }, [createMode, proxies, newProxy]);

  const send = async body => {
    setSending(true);
    setError("");
    setNotice("");
    setOpenReady(null);
    try {
      const reply = await sendInstanceCommand(body);
      await load();
      return reply || {};
    } catch (e) {
      if (mounted.current) setError(e.message);
      return null;
    } finally {
      if (mounted.current) setSending(false);
    }
  };

  const openCreateConfig = async spec => {
    setError("");
    setNotice("");
    try {
      const defaults = await fetchInstanceDefaults();
      setConfigDefaults(defaults);
      const initialFeatures = spec.group === "轻量浏览器"
        ? presetFeatures("browser", defaults.features)
        : (spec.group === "完整工作台" || spec.group === "Claude")
          ? presetFeatures("workbench", defaults.features)
          : clone(defaults.features);
      setConfigDraft({
        resources: {
          automatic: true,
          memory_gib: defaults.memory_gib,
          cpus: defaults.cpus,
          disk_gib: defaults.disk_gib,
        },
        features: initialFeatures,
      });
      setCreateConfig({ ...spec, requestId: crypto.randomUUID?.() || `${Date.now()}-${Math.random()}` });
    } catch (e) {
      setError(e.message);
    }
  };

  const create = async event => {
    event.preventDefault();
    const name = newName.trim();
    if (!name || !newProxy) return;
    await openCreateConfig({
      mode: "single",
      name,
      proxy: newProxy,
      base: newBase,
      group: newGroup.trim(),
      tags: parseTagsInput(newTags),
      total: 1,
    });
  };

  const openCreate = () => {
    setError("");
    setNotice("");
    setImportingOpen(false);
    setNewName(nextInstanceName(items || []));
    const activeBase = baseVersions.find(version => version.active)?.id || "";
    setNewBase(activeBase);
    setNewGroup("");
    setNewTags("");
    if (!newProxy && proxies.length) setNewProxy(suggestedProxy(proxies));
    setBatchProxies([]);
    setBatchCount("1");
    setBatchPrefix("cage");
    setBatchBase(activeBase);
    setBatchCreateGroup("");
    setBatchCreateTags("");
    setProxyQuery("");
    setProxyCountries([]);
    setVerifiedOnly(false);
    setUnusedOnly(false);
    setUniqueExitIP(false);
    setCreateMode("single");
  };

  const switchCreateMode = nextMode => {
    setError("");
    setNotice("");
    if (nextMode === "batch") {
      setBatchBase(current => current || baseVersions.find(version => version.active)?.id || "");
    }
    setCreateMode(nextMode);
  };

  const cancelCreateConfig = () => {
    if (configApplying) return;
    setCreateConfig(null);
    setConfigDraft(null);
    setError("");
  };

  const setConfigResource = (key, value) => {
    setConfigDraft(current => ({
      ...current,
      resources: { ...current.resources, automatic: false, [key]: value },
    }));
  };

  const updateConfigFeature = (path, value) => {
    setConfigDraft(current => {
      const next = clone(current);
      let target = next.features;
      for (const key of path.slice(0, -1)) target = target[key];
      target[path[path.length - 1]] = value;
      next.features.preset = "custom";
      return next;
    });
  };

  const confirmCreateConfig = async () => {
    if (!createConfig || !configDraft) return;
    setConfigApplying(true);
    setError("");
    setNotice("");
    try {
      let count = 0;
      let failures = [];
      const spec = { resources: configDraft.resources, features: configDraft.features };
      if (createConfig.mode === "single") {
        const reply = await postInstances({
          action: "create", request_id: createConfig.requestId, name: createConfig.name, proxy: createConfig.proxy, base: createConfig.base,
          ...(createConfig.group ? { group: createConfig.group } : {}),
          ...(createConfig.tags?.length ? { tags: createConfig.tags } : {}),
          ...spec,
        });
        if (reply?.id) count = 1;
      } else {
        const reply = await postInstances({
          action: "batch-create", request_id: createConfig.requestId, proxies: createConfig.proxies, count: createConfig.count,
          prefix: createConfig.prefix, base: createConfig.base,
          ...(createConfig.group ? { group: createConfig.group } : {}),
          ...(createConfig.tags?.length ? { tags: createConfig.tags } : {}),
          ...spec,
        });
        count = (reply?.created || []).length;
        failures = reply?.failed || [];
      }
      const presetLabel = configDraft.features.preset === "browser" ? tr("轻量浏览器") : configDraft.features.preset === "workbench" ? tr("完整工作台") : tr("自定义");
      if (failures.length) {
        setNotice(count ? tr("已创建 {0} 个实例，并统一应用“{1} · {2} GiB · {3} vCPU”。", count, presetLabel, configDraft.resources.memory_gib, configDraft.resources.cpus) : "");
        setError(failures.map(item => `${item.name || item.proxy}: ${localizeBackendMessage(item.error, tr)}`).join("\n"));
      } else if (createConfig.mode === "single") {
        setNotice(tr("已创建实例并应用“{0} · {1} GiB · {2} vCPU”。", presetLabel, configDraft.resources.memory_gib, configDraft.resources.cpus));
        setCreateMode("");
        setNewName("");
      } else {
        setNotice(tr("已创建 {0} 个实例，并统一应用“{1} · {2} GiB · {3} vCPU”。", count, presetLabel, configDraft.resources.memory_gib, configDraft.resources.cpus));
        setCreateMode("");
      }
      setCreateConfig(null);
      if (count) await load();
    } catch (e) {
      setError(e.message);
    } finally {
      if (mounted.current) setConfigApplying(false);
    }
  };

  const openImport = () => {
    setError("");
    setNotice("");
    setCreateMode("");
    setImportFile(null);
    setImportName(nextInstanceName(items || []));
    setImportProxy(suggestedProxy(proxies));
    setImportingOpen(true);
  };

  const importInstance = async event => {
    event.preventDefault();
    if (!importFile || !importProxy || !importName.trim()) return;
    setImporting(true);
    setError("");
    setNotice("");
    try {
      const reply = await importInstancePackage(importName.trim(), importProxy, importFile);
      setImportingOpen(false);
      setImportFile(null);
      setNotice(tr("已导入实例“{0}”。导入的虚拟机会在首次启动时使用新的机器标识和当前代理。", reply.name || importName.trim()));
      await load();
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setImporting(false);
    }
  };

  const createBatch = async event => {
    event.preventDefault();
    const count = Number(batchCount) || 1;
    await openCreateConfig({
      mode: "batch",
      proxies: batchProxies,
      count,
      prefix: batchPrefix.trim() || "cage",
      base: batchBase,
      group: batchCreateGroup.trim(),
      tags: parseTagsInput(batchCreateTags),
      total: batchProxies.length * count,
    });
  };

  const deleteSelectedInstances = async () => {
    const ids = [...selectedInstances];
    if (!ids.length) return;
    setBatchDeleteConfirm(false);
    setSending(true);
    setError("");
    setNotice("");
    const failures = [];
    let completed = 0;
    try {
      for (const id of ids) {
        const item = (items || []).find(other => other.id === id);
        if (!item) { completed++; continue; }
        try {
          if (!canDeleteInstance(item)) throw new Error("请先停止该实例");
          const deleted = await postInstances({ action: "delete", instance: id });
          if (!deleted?.operation_id) throw new Error("删除未开始");
          await waitInstanceOperation(deleted.operation_id);
        } catch (e) {
          failures.push(`${item.name}: ${e.message}`);
        }
        completed++;
        if (mounted.current) setBatchDeleteProgress(`${completed} / ${ids.length}`);
        await load();
      }
    } finally {
      if (mounted.current) {
        setSending(false);
        setBatchDeleteProgress("");
        setSelectedInstances(new Set());
        if (failures.length) setError(failures.join("\n"));
        else setNotice(`已删除 ${ids.length} 个实例。`);
      }
    }
  };

  const runBatch = async action => {
    const ids = [...selectedInstances];
    if (!ids.length) return;
    setSending(true);
    setError("");
    setNotice("");
    setBatchActionProgress("");
    try {
      const reply = await postInstances({ action: `batch-${action}`, instances: ids });
      const operations = reply?.operations || [];
      const failures = [...(reply?.failed || [])];
      let completed = 0;
      await Promise.all(operations.map(async op => {
        try {
          await waitInstanceOperation(op.operation_id);
        } catch (e) {
          failures.push({ name: op.instance, error: e.message });
        } finally {
          completed++;
          if (mounted.current) setBatchActionProgress(`${completed} / ${operations.length}`);
        }
      }));
      if (failures.length) setError(failures.map(item => `${item.name || item.proxy}: ${item.error}`).join("\n"));
      else setNotice(`已完成 ${operations.length} 个实例的批量操作。`);
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) {
        setSending(false);
        setBatchActionProgress("");
      }
      await load();
    }
  };

  const applyNetwork = next => {
    const now = performance.now();
    if (traffic.current && next) {
      const seconds = Math.max(0.2, (now - traffic.current.at) / 1000);
      const upload = next.guest_stats_available ? next.guest_upload_total : next.upload_total;
      const download = next.guest_stats_available ? next.guest_download_total : next.download_total;
      setNetworkRates({
        up: Math.max(0, (upload - traffic.current.up) / seconds),
        down: Math.max(0, (download - traffic.current.down) / seconds),
      });
    }
    if (next) {
      traffic.current = {
        at: now,
        up: Number(next.guest_stats_available ? next.guest_upload_total : next.upload_total) || 0,
        down: Number(next.guest_stats_available ? next.guest_download_total : next.download_total) || 0,
      };
    }
    setNetwork(next);
  };

  const showNetwork = async item => {
    if (networkId === item.id) {
      setNetworkId("");
      setNetwork(null);
      setNetworkError("");
      return;
    }
    setAppsPanelId("");
    setDesktopView(null);
    setNetworkId(item.id);
    setNetwork(null);
    setNetworkError("");
    traffic.current = null;
    setNetworkRates({ up: 0, down: 0 });
    setDnsDraft("");
    try {
      const next = await fetchInstanceNetwork(item.id);
      applyNetwork(next);
      setDnsDraft(next.dns_url || "");
      setPortDraft((next.port_forwards || []).map(forward => ({
        host_ip: forward.host_ip || "127.0.0.1", host_port: String(forward.host_port || ""),
        guest_ip: forward.guest_ip || "127.0.0.1", guest_port: String(forward.guest_port || ""), proto: forward.proto || "tcp",
      })));
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    }
  };

  const saveDNS = async item => {
    setDnsSaving(true);
    setNetworkError("");
    try {
      const reply = await updateInstanceNetwork(item.id, { action: "set-dns", dns_url: dnsDraft });
      setNetwork(current => current ? { ...current, dns_url: reply.dns_url } : current);
      setDnsDraft(reply.dns_url);
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    } finally {
      if (mounted.current) setDnsSaving(false);
    }
  };

  const savePortForwards = async item => {
    setPortSaving(true);
    setNetworkError("");
    try {
      const forwards = portDraft.map(forward => ({
        host_ip: forward.host_ip.trim(), host_port: Number(forward.host_port),
        guest_ip: forward.guest_ip.trim(), guest_port: Number(forward.guest_port), proto: forward.proto,
      }));
      const reply = await updateInstanceNetwork(item.id, { action: "set-port-forwards", port_forwards: forwards });
      setNetwork(current => current ? { ...current, port_forwards: reply.port_forwards } : current);
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    } finally {
      if (mounted.current) setPortSaving(false);
    }
  };

  const checkNetwork = async item => {
    setNetworkChecking(true);
    setNetworkError("");
    setError("");
    try {
      await runInstanceNetworkCheck(item.id);
      if (mounted.current && networkId === item.id) {
        applyNetwork(await fetchInstanceNetwork(item.id));
      }
      await load();
    } catch (e) {
      if (mounted.current) {
        setNetworkError(e.message);
        setError(e.message);
      }
    } finally {
      if (mounted.current) setNetworkChecking(false);
    }
  };

  useEffect(() => {
    if (!visible || !networkId) return undefined;
    let stopped = false;
    const timer = setInterval(async () => {
      try {
        const next = await fetchInstanceNetwork(networkId);
        if (!stopped && mounted.current) applyNetwork(next);
      } catch {
      }
    }, 3000);
    return () => { stopped = true; clearInterval(timer); };
  }, [visible, networkId]);

  const loadApps = async item => {
    setAppsLoading(true);
    setAppsError("");
    try {
      const reply = await fetchInstanceApps(item.id);
      if (mounted.current) setAppsData(reply);
      return reply;
    } catch (e) {
      if (mounted.current) setAppsError(e.message);
      return null;
    } finally {
      if (mounted.current) setAppsLoading(false);
    }
  };

  const showDesktop = async (item, target = { target: "browser" }) => {
    setAppsPanelId("");
    setDesktopView({ id: item.id, target });
    if (!appsData) await loadApps(item);
  };

  const open = async (item, browserView = false) => {
    if (openingId) return;
    setOpeningId(item.id);
    setOpenReady(null);
    const clientMode = hostClientMode();
    try {
      if (clientMode === "desktop") {
        const reply = await postInstances({ action: "open", instance: item.id, ...(browserView && { browser_view: true }), client_mode: clientMode });
        if (reply?.url) {
          const tab = openUrlInNewTab(reply.url);
          if (tab.blocked) setOpenReady({ url: reply.url, name: item.name, kind: "workbench" });
        }
        return;
      }
      const tab = await openAsyncUrlInNewTab(async () => {
        const reply = await postInstances({ action: "open", instance: item.id, ...(browserView && { browser_view: true }), client_mode: clientMode });
        return reply?.url || "";
      });
      if (tab.blocked && tab.url) {
        setOpenReady({ url: tab.url, name: item.name, kind: "workbench" });
      }
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setOpeningId("");
    }
  };

  const openSettings = async item => {
    setOpenReady(null);
    const clientMode = hostClientMode();
    try {
      const lease = await fetchInstanceSettingsLease();
      const holder = lease.holder;
      if (holder?.dirty && holder.instance !== item.id) {
        const holderName = items.find(other => other.id === holder.instance)?.name || holder.instance;
        if (!window.confirm(tr("实例“{0}”的设置尚未保存。放弃修改并打开“{1}”的设置？", holderName, item.name))) return;
        await releaseInstanceSettingsLease(holder.session);
      } else if (holder && holder.instance !== item.id) {
        await releaseInstanceSettingsLease(holder.session);
      }
      if (clientMode === "desktop") {
        const reply = await openInstanceSettingsWindow(item.id);
        if (reply?.url) {
          const tab = openUrlInNewTab(reply.url);
          if (tab.blocked) setOpenReady({ url: reply.url, name: item.name, kind: "settings" });
        }
        return;
      }
      const tab = await openAsyncUrlInNewTab(async () => {
        const reply = await openInstanceSettingsWindow(item.id);
        return reply?.url || "";
      });
      if (tab.blocked && tab.url) {
        setOpenReady({ url: tab.url, name: item.name, kind: "settings" });
      }
    } catch (e) {
      setError(e.message);
    }
  };

  const submitForm = async event => {
    event.preventDefault();
    if (form.kind === "set-labels") {
      setSending(true);
      setError("");
      setNotice("");
      try {
        await postInstances({ action: "set-group", instance: form.id, group: String(form.group || "").trim() });
        const pendingTags = parseTagsInput(form.tagInput);
        const nextTags = pendingTags.length ? [...new Set([...(form.tags || []), ...pendingTags])] : (form.tags || []);
        await postInstances({ action: "set-tags", instance: form.id, tags: nextTags });
        await load();
        if (mounted.current) {
          setForm(null);
          setNotice(tr("已保存分组与标签"));
        }
      } catch (e) {
        if (mounted.current) setError(e.message);
      } finally {
        if (mounted.current) setSending(false);
      }
      return;
    }
    const body = { action: form.kind, instance: form.id };
    if (form.kind === "rename" || form.kind === "clone") body.name = form.value.trim();
    if (form.kind === "clone" || form.kind === "set-proxy") body.proxy = form.proxy;
    if (form.kind === "delete") {
      const current = items.find(item => item.id === form.id);
      if (current && !canDeleteInstance(current)) {
        setError(tr("删除只支持已停止实例，请先停止运行中的实例。"));
        return;
      }
    }
    if (form.kind === "reinitialize") {
      const reply = await send(body);
      if (!reply?.operation_id) return;
      setSending(true);
      try {
        await waitInstanceOperation(reply.operation_id);
        if (mounted.current) setNotice(tr("实例已重新初始化，代理保持不变。启动后将使用当前基础环境。"));
        if (mounted.current) setForm(null);
      } catch (e) {
        if (mounted.current) setError(tr("重新初始化失败：{0}", e.message));
      } finally {
        if (mounted.current) setSending(false);
        await load();
      }
      return;
    }
    if (await send(body)) setForm(null);
  };

  const run = item => action => {
    if (action === "open") return open(item);
    if (action === "rename") return setForm({ id: item.id, kind: action, value: item.name });
    if (action === "clone") return setForm({
      id: item.id,
      kind: action,
      value: copyName(item.name, items),
      proxy: proxies.some(proxy => proxy.id === item.proxy && !proxy.problem) ? item.proxy : suggestedProxy(proxies),
    });
    if (action === "set-proxy") return setForm({
      id: item.id,
      kind: action,
      proxy: proxies.some(proxy => proxy.id === item.proxy && !proxy.problem) ? item.proxy : suggestedProxy(proxies),
    });
    if (action === "delete") return setForm({ id: item.id, kind: action, value: "" });
    if (action === "reinitialize") return setForm({ id: item.id, kind: action, value: "" });
    if (action === "start") {
      return (async () => {
        const reply = await send({ action, instance: item.id });
        if (!reply) return;
        let opened = null;
        try {
          if (mounted.current) setOpeningId(item.id);
          opened = await postInstances({ action: "open", instance: item.id, browser_view: true, client_mode: hostClientMode() });
          if (opened?.url) {
            const tab = openUrlInNewTab(opened.url);
            if (tab.blocked) setOpenReady({ url: opened.url, name: item.name, kind: "workbench" });
          }
        } catch (e) {
          if (mounted.current) setError(e.message);
        } finally {
          if (mounted.current) setOpeningId("");
        }
        try {
          await waitInstanceOperation(reply.operation_id);
        } catch (e) {
          if (mounted.current) setError(e.message);
        } finally {
          await load();
        }
        if (!opened) {
          try {
            if (mounted.current) setOpeningId(item.id);
            opened = await postInstances({ action: "open", instance: item.id, browser_view: true, client_mode: hostClientMode() });
            if (opened?.url) {
              const tab = openUrlInNewTab(opened.url);
              if (tab.blocked) setOpenReady({ url: opened.url, name: item.name, kind: "workbench" });
            }
          } catch (e) {
            if (mounted.current) setError(e.message);
          } finally {
            if (mounted.current) setOpeningId("");
          }
        }
      })();
    }
    return send({ action, instance: item.id });
  };

  const stateLabels = {
    running: tr("运行中"), service: tr("仅后台服务运行"), stopped: tr("已停止"),
    reinitializing: tr("重新初始化中，或上次初始化没有完成"),
    cloning: tr("复制中，或上次复制没有完成"), deleting: tr("正在删除，或上次删除没有完成"), unknown: tr("状态未知"),
  };
  const busyLabels = {
    start: tr("正在启动…"), stop: tr("正在停止…"), restart: tr("正在重启…"), clone: tr("正在复制…"), delete: tr("正在删除…"), reinitialize: tr("正在重新初始化…"),
  };
  const noProxy = proxies.length === 0;
  const usableProxies = proxies.filter(p => !p.problem);
  const usableProxyIDs = new Set(usableProxies.map(p => p.id));
  const countryNames = {};
  const countryCounts = {};
  for (const proxy of usableProxies) {
    const info = exitOf(proxy, exitInfo).verification || {};
    const code = String(info.country_code || proxy.exit_policy?.country_code || "").toUpperCase();
    if (code) {
      countryNames[code] = info.country || code;
      countryCounts[code] = (countryCounts[code] || 0) + 1;
    }
  }
  const countryOptions = Object.entries(countryNames)
    .map(([code, name]) => [code, name, countryCounts[code] || 0])
    .sort(([a], [b]) => a.localeCompare(b));
  const proxyUsageMap = buildProxyGroupUsage(usableProxies, items || [], batchCreateGroup);
  const filteredBatchProxies = filterBatchProxies(usableProxies, exitInfo, {
    query: proxyQuery, countries: proxyCountries, verifiedOnly, unusedOnly, uniqueExitIP,
    instances: items || [], targetGroup: batchCreateGroup,
  });
  const allFilteredSelected = filteredBatchProxies.length > 0 && filteredBatchProxies.every(proxy => batchProxies.includes(proxy.id));
  const someFilteredSelected = filteredBatchProxies.some(proxy => batchProxies.includes(proxy.id));
  const proxyById = new Map(proxies.map(p => [p.id, p]));
  const instCountryNames = {};
  const instCountryCounts = {};
  for (const inst of items || []) {
    const code = instanceCountryCode(inst, proxyById, exitInfo);
    if (!code) continue;
    const proxy = inst.proxy ? proxyById.get(inst.proxy) : null;
    const info = proxy ? (exitOf(proxy, exitInfo).verification || {}) : {};
    instCountryNames[code] = info.country || code;
    instCountryCounts[code] = (instCountryCounts[code] || 0) + 1;
  }
  const instanceCountryOptions = Object.entries(instCountryNames)
    .map(([code, name]) => [code, name, instCountryCounts[code] || 0])
    .sort(([a], [b]) => a.localeCompare(b));
  const filtered = sortInstances(filterInstances(items || [], filterName, filterProxy, filterStatus, filterGroup, filterTag, filterCountry, proxyById, exitInfo), sortOrder);
  const labels = {
    ...instanceLabels(items || []),
    groupedCount: (items || []).filter(item => Boolean(String(item?.group || "").trim())).length,
  };
  const selectableInstances = filtered.filter(canBatchSelect);
  const allSelected = selectableInstances.length > 0 && selectableInstances.every(item => selectedInstances.has(item.id));
  const someSelected = selectedInstances.size > 0;
  const selectedCanDelete = selectedInstances.size > 0 && [...selectedInstances].every(id => {
    const item = (items || []).find(other => other.id === id);
    return item && canDeleteInstance(item);
  });
  const filtering = Boolean(filterName.trim() || filterProxy || filterCountry || filterStatus || filterGroup || filterTag);
  const clearFilters = () => { setFilterName(""); setFilterProxy(""); setFilterCountry(""); setFilterStatus(""); setFilterGroup(""); setFilterTag(""); };
  const setLabels = async (action, extra) => {
    const ids = [...selectedInstances];
    if (!ids.length || sending) return;
    setSending(true); setError(""); setNotice("");
    try {
      const reply = await postInstances({ action, instances: ids, ...extra });
      const failed = reply.failed || [];
      if (failed.length) setError(failed.map(item => `${item.name || item.instance}: ${localizeBackendMessage(item.error, tr)}`).join("\n"));
      await load();
      setNotice(tr("已保存"));
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setSending(false);
    }
  };
  const toggleAll = () => setSelectedInstances(allSelected ? new Set() : new Set(selectableInstances.map(item => item.id)));
  const toggleProxy = id => setBatchProxies(current => current.includes(id) ? current.filter(value => value !== id) : [...current, id]);
  const toggleFilteredProxies = () => {
    const ids = filteredBatchProxies.map(proxy => proxy.id);
    setBatchProxies(current => {
      const next = new Set(current);
      if (allFilteredSelected) for (const id of ids) next.delete(id);
      else for (const id of ids) next.add(id);
      return [...next];
    });
  };
  const verifyBatchExits = async () => {
    const targets = [...filteredBatchProxies];
    if (!targets.length || verifying) return;
    setVerifying(true);
    setVerifyProgress({ done: 0, total: targets.length });
    let cursor = 0, done = 0;
    try {
      const worker = async () => {
        for (;;) {
          const index = cursor++;
          if (index >= targets.length) return;
          const proxy = targets[index];
          try {
            const verification = await ensureProxyExitStatus(proxy.id, true);
            if (mounted.current) setExitInfo(current => ({ ...current, [proxy.id]: { state: "fresh", verification } }));
          } catch (e) {
            if (mounted.current) setExitInfo(current => ({ ...current, [proxy.id]: { state: "failed", reason: e.message, verification: current[proxy.id]?.verification } }));
          }
          done++;
          if (mounted.current) setVerifyProgress({ done, total: targets.length });
        }
      };
      await Promise.all(Array.from({ length: Math.min(6, targets.length) }, worker));
    } finally {
      if (mounted.current) setVerifying(false);
    }
  };

  const refreshExits = () => {
    const bound = new Set((items || []).map(item => item.proxy).filter(Boolean));
    for (const proxy of proxies) {
      if (bound.has(proxy.id)) void ensureProxyExit(proxy, true);
    }
  };

  const totalCount = (items || []).length;
  const runningCount = (items || []).filter(item => instanceState(item) === "running").length;
  const stoppedCount = (items || []).filter(item => instanceState(item) === "stopped").length;
  const totalDiskBytes = (items || []).reduce((sum, item) => sum + (Number(item.disk_bytes) || 0), 0);

  return (
    <div className="hub-panel">
      <section className="instances-overview">
        <div className="instances-stats">
          <span className="hub-badge">{tr("{0} 个实例", totalCount)}</span>
          <span className={`instances-stat-tag${runningCount > 0 ? " is-running" : ""}`}>{tr("运行中 {0}", runningCount)}</span>
          <span className="instances-stat-tag">{tr("总磁盘 {0}", formatBytes(totalDiskBytes))}</span>
        </div>
        <div className="instances-primary-actions">
          <button className="primary" onClick={openCreate} disabled={sending}><Plus size={15} />{tr("新建实例")}</button>
          <button className="quiet-button" onClick={openImport} disabled={sending || usableProxies.length === 0}><Upload size={15} />{tr("导入")}</button>
          <button className="quiet-button" onClick={refreshExits} disabled={sending || !coreRunning || ensuringCount > 0 || !(items || []).some(item => item.proxy)}>
            {ensuringCount > 0 ? <LoaderCircle size={14} className="spin" /> : <Network size={14} />}
            {ensuringCount > 0 ? tr("出口检测中…") : tr("刷新出口")}
          </button>
          <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
      </section>

      {noProxy && items !== null && (
        <div className="hub-callout">
          <span>{tr("新建实例前，请先在代理管理中导入节点并新建一个代理。")}</span>
          <button className="primary" onClick={onProxies}><Network size={14} />{tr("前往代理管理")}</button>
        </div>
      )}

      {createMode && !createConfig && (
        <section className="instances-create-card">
          <div className="instances-create-bar">
            <div className="instances-create-tabs" role="tablist">
              <button type="button" role="tab" aria-selected={createMode === "single"} className={`instances-create-tab${createMode === "single" ? " active" : ""}`} onClick={() => switchCreateMode("single")}>
                {tr("单个新建")}
              </button>
              <button type="button" role="tab" aria-selected={createMode === "batch"} className={`instances-create-tab${createMode === "batch" ? " active" : ""}`} disabled={usableProxies.length === 0} onClick={() => switchCreateMode("batch")}>
                {tr("批量新建")}
              </button>
            </div>
            <button className="quiet-button" type="button" onClick={() => setCreateMode("")}>{tr("取消")}</button>
          </div>
          {createMode === "single" ? (
            <CreateInstanceForm
              hideHeader
              newName={newName}
              setNewName={setNewName}
              newProxy={newProxy}
              setNewProxy={setNewProxy}
              newBase={newBase}
              setNewBase={setNewBase}
              newGroup={newGroup}
              setNewGroup={setNewGroup}
              newTags={newTags}
              setNewTags={setNewTags}
              proxies={proxies}
              baseVersions={baseVersions}
              sending={sending}
              onSubmit={create}
              onCancel={() => setCreateMode("")}
            />
          ) : (
            <BatchCreateInstanceForm
              hideHeader
              proxyQuery={proxyQuery}
              setProxyQuery={setProxyQuery}
              proxyCountries={proxyCountries}
              setProxyCountries={setProxyCountries}
              countryOptions={countryOptions}
              verifiedOnly={verifiedOnly}
              setVerifiedOnly={setVerifiedOnly}
              unusedOnly={unusedOnly}
              setUnusedOnly={setUnusedOnly}
              uniqueExitIP={uniqueExitIP}
              setUniqueExitIP={setUniqueExitIP}
              verifying={verifying}
              verifyProgress={verifyProgress}
              verifyBatchExits={verifyBatchExits}
              totalUsableProxies={usableProxies.length}
              filteredBatchProxies={filteredBatchProxies}
              allFilteredSelected={allFilteredSelected}
              someFilteredSelected={someFilteredSelected}
              toggleFilteredProxies={toggleFilteredProxies}
              batchProxies={batchProxies}
              setBatchProxies={setBatchProxies}
              toggleProxy={toggleProxy}
              exitInfo={exitInfo}
              proxyUsageMap={proxyUsageMap}
              availableGroups={labels.groups}
              batchCount={batchCount}
              setBatchCount={setBatchCount}
              batchPrefix={batchPrefix}
              setBatchPrefix={setBatchPrefix}
              batchCreateGroup={batchCreateGroup}
              setBatchCreateGroup={setBatchCreateGroup}
              batchCreateTags={batchCreateTags}
              setBatchCreateTags={setBatchCreateTags}
              baseVersions={baseVersions}
              batchBase={batchBase}
              setBatchBase={setBatchBase}
              sending={sending}
              onSubmit={createBatch}
              onCancel={() => setCreateMode("")}
            />
          )}
        </section>
      )}

      {importingOpen && (
        <ImportInstanceForm
          importFile={importFile}
          setImportFile={setImportFile}
          importName={importName}
          setImportName={setImportName}
          importProxy={importProxy}
          setImportProxy={setImportProxy}
          proxies={proxies}
          importing={importing}
          onSubmit={importInstance}
          onCancel={() => setImportingOpen(false)}
        />
      )}

      <GroupSuggestionsDatalist groups={labels.groups} />
      {someSelected ? (
        <InstancesBatchBar
          allSelected={allSelected}
          someSelected={someSelected}
          selectableInstances={selectableInstances}
          toggleAll={toggleAll}
          selectedInstances={selectedInstances}
          batchActionProgress={batchActionProgress}
          batchDeleteProgress={batchDeleteProgress}
          selectedCanDelete={selectedCanDelete}
          sending={sending}
          setBatchDeleteConfirm={setBatchDeleteConfirm}
          runBatch={runBatch}
          batchGroup={batchGroup}
          setBatchGroup={setBatchGroup}
          batchTags={batchTags}
          setBatchTags={setBatchTags}
          setLabels={setLabels}
          clearSelection={() => setSelectedInstances(new Set())}
        />
      ) : (
        <InstancesFilterBar
          allSelected={allSelected}
          someSelected={someSelected}
          selectableInstances={selectableInstances}
          toggleAll={toggleAll}
          filterName={filterName}
          setFilterName={setFilterName}
          filterProxy={filterProxy}
          setFilterProxy={setFilterProxy}
          filterCountry={filterCountry}
          setFilterCountry={setFilterCountry}
          instanceCountryOptions={instanceCountryOptions}
          filterStatus={filterStatus}
          setFilterStatus={setFilterStatus}
          totalCount={totalCount}
          runningCount={runningCount}
          stoppedCount={stoppedCount}
          filteredCount={filtered.length}
          sortOrder={sortOrder}
          setSortOrder={setSortOrder}
          filterGroup={filterGroup}
          setFilterGroup={setFilterGroup}
          filterTag={filterTag}
          setFilterTag={setFilterTag}
          filtering={filtering}
          clearFilters={clearFilters}
          viewMode={viewMode}
          setViewMode={setViewMode}
          proxies={proxies}
          labels={labels}
        />
      )}

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {openReady && (
        <div className="hub-callout" role="status">
          <span>
            {openReady.kind === "settings"
              ? tr("“{0}”的设置页已就绪。浏览器阻止了自动打开，请手动继续。", openReady.name)
              : tr("“{0}”的工作台已就绪。浏览器阻止了自动打开，请手动继续。", openReady.name)}
          </span>
          <a className="primary button-link" href={openReady.url} target="_blank" rel="noopener noreferrer" onClick={() => setOpenReady(null)}>
            {openReady.kind === "settings" ? tr("打开设置") : tr("打开工作台")}
          </a>
        </div>
      )}
      {(error || listError) && <p className="hub-error" role="alert">{error || listError}</p>}
      {items === null && !error && <p className="field-help">{tr("正在读取实例…")}</p>}

      {items && items.length === 0 && (
        <div className="instances-empty">
          <div className="instances-empty-icon"><Server size={24} /></div>
          <h3>{tr("还没有实例")}</h3>
          <p>{tr("创建一个独立环境，然后从所选代理联网。")}</p>
          <button className="primary" onClick={openCreate}><Plus size={15} />{tr("新建实例")}</button>
        </div>
      )}
      {items && items.length > 0 && filtered.length === 0 && (
        <div className="instances-empty compact">
          <div className="instances-empty-icon"><Search size={22} /></div>
          <h3>{tr("没有匹配的实例")}</h3>
          <button className="quiet-button" onClick={clearFilters}>{tr("清除筛选")}</button>
        </div>
      )}
      {batchDeleteConfirm && (
        <div className="hub-callout">
          <span>{tr("将删除 {0} 个实例，无法恢复。", selectedInstances.size)}</span>
          <div className="hub-form-actions">
            <button className="quiet-button" type="button" onClick={() => setBatchDeleteConfirm(false)}>{tr("取消")}</button>
            <button className="primary danger" type="button" disabled={sending} onClick={deleteSelectedInstances}>{tr("确认删除")}</button>
          </div>
        </div>
      )}
      {batchDeleteProgress && <p className="hub-notice" role="status">{batchDeleteProgress}</p>}
      {createConfig && configDraft && configDefaults && (
        <CreateConfigModal
          createConfig={createConfig}
          configDraft={configDraft}
          setConfigDraft={setConfigDraft}
          configDefaults={configDefaults}
          configApplying={configApplying}
          error={error}
          setConfigResource={setConfigResource}
          updateConfigFeature={updateConfigFeature}
          onCancel={cancelCreateConfig}
          onConfirm={confirmCreateConfig}
        />
      )}
      {filtered.length > 0 && (
        <InstanceList
          items={items}
          filtered={filtered}
          viewMode={viewMode}
          visible={visible}
          openingId={openingId}
          sending={sending}
          coreRunning={coreRunning}
          proxies={proxies}
          usableProxyIDs={usableProxyIDs}
          exitInfo={exitInfo}
          selectedInstances={selectedInstances}
          setSelectedInstances={setSelectedInstances}
          form={form}
          setForm={setForm}
          submitForm={submitForm}
          run={run}
          open={open}
          openSettings={openSettings}
          networkId={networkId}
          network={network}
          networkError={networkError}
          networkRates={networkRates}
          dnsDraft={dnsDraft}
          setDnsDraft={setDnsDraft}
          dnsSaving={dnsSaving}
          saveDNS={saveDNS}
          portDraft={portDraft}
          setPortDraft={setPortDraft}
          portSaving={portSaving}
          savePortForwards={savePortForwards}
          networkChecking={networkChecking}
          checkNetwork={checkNetwork}
          showNetwork={showNetwork}
          appsPanelId={appsPanelId}
          appsData={appsData}
          appsLoading={appsLoading}
          appsError={appsError}
          loadApps={loadApps}
          showDesktop={showDesktop}
          desktopView={desktopView}
          setDesktopView={setDesktopView}
          stateLabels={stateLabels}
          busyLabels={busyLabels}
        />
      )}
    </div>
  );
}
