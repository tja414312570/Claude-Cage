import React, { useEffect, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { Activity, Blocks, KeyRound, Layers, Mail, Network, Settings } from "lucide-react";
import { applyInterfaceLanguage, prepareInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { hubApi, openSession, reconnectHub, subscribeHubConnection } from "./api.mjs";
import { InstancesPage } from "./instances";
import { InstanceSettingsPage } from "./instance-settings";
import { ProxiesPage } from "./proxies";
import { SystemPage } from "./system";
import { VaultPage } from "./vault";
import { MailPage } from "./mail";
import { BaseSetup } from "./base-setup";
import { OperationsPage } from "./operations";
import { AppsPage, AppWindowPage } from "./apps";
import { AppMenuPage, menuIcon, useAppMenus } from "./app-menus";
import { ApprovalModal } from "./authz.jsx";
import { BrowserActionModal } from "./browser-action-modal.jsx";
import { nativeBridge } from "./runtime-env.mjs";
import { HubStatusBar } from "./status-bar";
import { baseSetupVisible } from "./setup-state";
import logo from "../logo.png";
import "../style.css";
import "./hub.css";
import "./mail.css";

const pages = [
  { id: "instances", icon: Layers },
  { id: "mail", icon: Mail },
  { id: "apps", icon: Blocks },
  { id: "operations", icon: Activity },
  { id: "proxies", icon: Network },
  { id: "vault", icon: KeyRound },
  { id: "system", icon: Settings },
];
const validPages = new Set(pages.map(page => page.id));

// An app menu's route is #app-menu/<app>/<menu>, outside validPages since the
// set of apps is dynamic.
function routeFromLocation() {
  const parts = location.hash.slice(1).split("/");
  if (parts[0] === "app-menu") return { page: "app-menu", subpage: "", app: decodeURIComponent(parts[1] || ""), menu: decodeURIComponent(parts[2] || "") };
  return {
    page: validPages.has(parts[0]) ? parts[0] : "instances",
    subpage: parts[1] || "",
  };
}

function Hub() {
  const tr = useTranslation();
  const labels = { instances: tr("实例管理"), mail: tr("邮箱管理"), apps: tr("应用中心"), operations: tr("操作"), proxies: tr("代理管理"), vault: tr("密码保险箱"), system: tr("系统设置") };
  const initialHash = location.hash.slice(1).split("/");
  const settingsInstance = initialHash[0] === "instance-settings" ? decodeURIComponent(initialHash[1] || "") : "";
  // An app's own window: #app-window/<app>/<action>[/<run>].
  const appWindow = initialHash[0] === "app-window"
    ? { name: decodeURIComponent(initialHash[1] || ""), action: decodeURIComponent(initialHash[2] || ""), run: decodeURIComponent(initialHash[3] || "") }
    : null;
  const [state, setState] = useState({ ready: false, error: "" });
  const [disconnected, setDisconnected] = useState(false);
  const [connecting, setConnecting] = useState(false);
  // A hash change between two runs of the same app window leaves the page
  // state untouched; the tick re-reads the address for the window's runId.
  const [, setHashTick] = useState(0);
  const initialRoute = routeFromLocation();
  const [page, setPage] = useState(() => initialRoute.page);
  const [subpage, setSubpage] = useState(() => initialRoute.subpage);
  const [appMenu, setAppMenu] = useState(() => (initialRoute.page === "app-menu" ? { app: initialRoute.app, menu: initialRoute.menu } : null));
  const [hub, setHub] = useState(null);
  const [later, setLater] = useState(() => sessionStorage.getItem("cage-hub-setup-later") === "1");
  const [forceSetup, setForceSetup] = useState(false);
  const { menus, ready: menusReady } = useAppMenus(state.ready);
  const activeKey = page === "app-menu" && appMenu ? `app-menu/${appMenu.app}/${appMenu.menu}` : page;
  const [visited, setVisited] = useState(() => [activeKey]);
  useEffect(() => {
    setVisited(list => (list.includes(activeKey) ? list : [...list, activeKey]));
  }, [activeKey]);
  // The content area scrolls as a whole, so each page's position is kept and
  // put back when it becomes visible again.
  const contentRef = useRef(null);
  const scrollRef = useRef({});
  const saveScroll = () => {
    if (contentRef.current) scrollRef.current[activeKey] = contentRef.current.scrollTop;
  };
  useEffect(() => {
    if (contentRef.current) contentRef.current.scrollTop = scrollRef.current[activeKey] || 0;
  }, [activeKey]);
  const menuLabel = useMemo(
    () => appMenu ? menus.find(m => m.app === appMenu.app && m.id === appMenu.menu)?.title || appMenu.menu : "",
    [appMenu, menus],
  );
  const navigate = (nextPage, nextSubpage = "") => {
    saveScroll();
    setPage(nextPage);
    setSubpage(nextSubpage);
    setAppMenu(null);
    history.pushState(null, "", `#${nextPage}${nextSubpage ? `/${nextSubpage}` : ""}`);
  };
  const navigateToMenu = (app, menu) => {
    saveScroll();
    setPage("app-menu");
    setAppMenu({ app, menu });
    history.pushState(null, "", `#app-menu/${encodeURIComponent(app)}/${encodeURIComponent(menu)}`);
  };
  useEffect(() => {
    if (!menusReady || page !== "app-menu" || !appMenu) return;
    if (!menus.some(m => m.app === appMenu.app && m.id === appMenu.menu)) navigate("apps");
  }, [menusReady, menus, page, appMenu]);

  useEffect(() => {
    const mode = hub?.settings?.theme || "system";
    const mql = window.matchMedia?.("(prefers-color-scheme: dark)");
    const syncTheme = () => {
      const resolved = mode === "system" ? (mql?.matches ? "dark" : "light") : mode;
      if (resolved === "dark") {
        document.documentElement.dataset.theme = "dark";
        document.documentElement.style.colorScheme = "dark";
      } else {
        delete document.documentElement.dataset.theme;
        document.documentElement.style.colorScheme = "light";
      }
    };
    syncTheme();
    if (mode !== "system" || !mql) return undefined;
    mql.addEventListener?.("change", syncTheme);
    return () => mql.removeEventListener?.("change", syncTheme);
  }, [hub?.settings?.theme]);

  const applyLanguage = async info => {
    const catalog = await prepareInterfaceLanguage(info.active_language);
    await applyInterfaceLanguage({ language: info.language, active: info.active_language }, catalog);
  };

  const acceptHub = async info => {
    await applyLanguage(info).catch(() => {});
    setHub(info);
    setState({ ready: true, error: "" });
    const native = nativeBridge();
    void native?.postMessage({ action: "workbenchReady" })?.catch(() => {});
  };
  const reconnect = async () => {
    if (connecting) return;
    setConnecting(true);
    setState(previous => ({ ...previous, error: "" }));
    try {
      const info = await reconnectHub();
      if (info) await acceptHub(info);
    } catch (error) {
      setState(previous => ({ ...previous, error: error.message }));
    } finally {
      setConnecting(false);
    }
  };
  useEffect(() => subscribeHubConnection(setDisconnected), []);

  useEffect(() => {
    (async () => {
      try {
        await openSession();
        await acceptHub(await hubApi("/hub"));
      } catch (e) {
        setState({ ready: false, error: e.message });
      }
    })();
  }, []);

  useEffect(() => {
    if (!appWindow) document.title = tr("Cage 管理中心");
  });
  useEffect(() => {
    const sync = () => {
      const route = routeFromLocation();
      saveScroll();
      setPage(route.page);
      setSubpage(route.subpage);
      setAppMenu(route.page === "app-menu" ? { app: route.app, menu: route.menu } : null);
      setHashTick(t => t + 1);
    };
    window.addEventListener("popstate", sync);
    window.addEventListener("hashchange", sync);
    return () => {
      window.removeEventListener("popstate", sync);
      window.removeEventListener("hashchange", sync);
    };
  }, []);

  const reconnectButton = <button type="button" className="quiet-button" disabled={connecting} onClick={reconnect}>
    {connecting ? tr("正在连接…") : tr("重新连接")}
  </button>;
  const connectionNotice = disconnected && <div className="hub-callout hub-connection-notice" role="status">
    <span>{state.error || tr("连接中断")}</span>{reconnectButton}
  </div>;
  if (!state.ready) {
    return (
      <main className="hub-start" role={state.error ? "alert" : "status"}>
        <img src={logo} alt="" width="56" height="56" />
        <p>{state.error || tr("正在打开管理中心…")}</p>
        {state.error && reconnectButton}
      </main>
    );
  }
  if (settingsInstance) return <>{connectionNotice}<InstanceSettingsPage id={settingsInstance} /><ApprovalModal active={state.ready} /><BrowserActionModal active={state.ready} /></>;
  if (appWindow) return <>{connectionNotice}<AppWindowPage name={appWindow.name} actionId={appWindow.action} runId={appWindow.run} /><ApprovalModal active={state.ready} /><BrowserActionModal active={state.ready} /></>;
  // Then the base environment every instance is copied from.
  if (baseSetupVisible(hub, later, forceSetup)) {
    return <>{connectionNotice}<BaseSetup
      storageRoot={hub.root}
      onDone={async () => { setForceSetup(false); setHub(await hubApi("/hub")); }}
      onLater={() => { sessionStorage.setItem("cage-hub-setup-later", "1"); setLater(true); setForceSetup(false); }}
    /><ApprovalModal active={state.ready} /><BrowserActionModal active={state.ready} /></>;
  }
  // Every page that has been opened stays mounted; only the active one is
  // shown, and it is told when it becomes visible again so it can refresh.
  const renderPage = (key, active) => {
    if (key.startsWith("app-menu/")) {
      const [, app, menu] = key.split("/");
      return <AppMenuPage app={app} menu={menu} active={active} />;
    }
    switch (key) {
      case "instances": return <InstancesPage active={active} onProxies={() => navigate("proxies")} />;
      case "mail": return <MailPage active={active} />;
      case "apps": return <AppsPage active={active} initialTab={subpage} />;
      case "operations": return <OperationsPage active={active} />;
      case "proxies": return <ProxiesPage active={active} initialTab={subpage} storageRoot={hub?.root || ""} />;
      case "vault": return <VaultPage active={active} />;
      case "system": return <SystemPage active={active} initialTab={subpage} hub={hub} onLanguage={async info => { await applyLanguage(info); setHub(info); }} onHubChange={setHub} />;
      default: return null;
    }
  };
  return (
    <div className="hub">
      <div className="hub-frame">
      <nav className="hub-nav" aria-label={tr("管理中心")}>
        <div className="hub-brand"><img src={logo} alt="" width="28" height="28" /><strong>Cage</strong></div>
        {pages.map(p => (
          <button key={p.id} className={`hub-nav-link ${page === p.id ? "selected" : ""}`} aria-current={page === p.id ? "page" : undefined}
            onClick={() => navigate(p.id)}>
            <p.icon size={17} aria-hidden="true" />{labels[p.id]}
          </button>
        ))}
        {menus.length > 0 && <div className="hub-nav-separator" role="separator" />}
        {menus.map(m => {
          const Icon = menuIcon(m.icon);
          const selected = page === "app-menu" && appMenu?.app === m.app && appMenu?.menu === m.id;
          return (
            <button key={`${m.app}/${m.id}`} className={`hub-nav-link ${selected ? "selected" : ""}`} aria-current={selected ? "page" : undefined}
              onClick={() => navigateToMenu(m.app, m.id)}>
              <Icon size={17} aria-hidden="true" />{tr(m.title)}
            </button>
          );
        })}
      </nav>
      <div className="hub-body">
      <main className="hub-main" aria-labelledby="hub-title">
        <header className="hub-header"><h1 id="hub-title">{page === "app-menu" ? tr(menuLabel) : labels[page]}</h1></header>
        <div className="hub-content" ref={contentRef}>
          {connectionNotice}
          {page === "instances" && !hub?.base_ready && (
            <div className="hub-panel"><div className="hub-callout">
              <span>{tr("基础环境尚未准备好。实例要从基础环境复制系统和软件，请先完成首次设置。")}</span>
              <button className="primary" onClick={() => { sessionStorage.removeItem("cage-hub-setup-later"); setLater(false); setForceSetup(true); }}>{tr("继续首次设置")}</button>
            </div></div>
          )}
          {visited.map(key => (
            <div key={key} className="hub-page" hidden={key !== activeKey}>{renderPage(key, key === activeKey)}</div>
          ))}
        </div>
      </main>
      </div>
      </div>
      <HubStatusBar />
      <ApprovalModal active={state.ready} />
      <BrowserActionModal active={state.ready} />
    </div>
  );
}

createRoot(document.getElementById("root")).render(<Hub />);
