package hubserver

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// doctorCheck is one line of the Hub's own health check. State is ok, warn,
// fail or info; Detail is what the check saw.
type doctorCheck struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// hubDoctor checks what the Hub can see of itself: the base environment, the
// shared proxy core, the instances, the host's memory headroom and the jobs
// still running. It changes nothing.
func (s *Server) hubDoctor(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	checks := []doctorCheck{{ID: "version", State: "info", Detail: fmt.Sprintf("%s · %s/%s", version.Version, runtime.GOOS, runtime.GOARCH)}}

	if s.Instances.BaseReady() {
		checks = append(checks, doctorCheck{ID: "base", State: "ok", Detail: "基础环境已就绪"})
	} else {
		checks = append(checks, doctorCheck{ID: "base", State: "fail", Detail: "基础环境尚未构建，新实例无法启动"})
	}

	if s.Proxies == nil {
		checks = append(checks, doctorCheck{ID: "proxy", State: "warn", Detail: "代理管理不可用"})
	} else if st, err := s.Proxies.Status(ctx); err != nil {
		checks = append(checks, doctorCheck{ID: "proxy", State: "fail", Detail: "读取代理状态失败：" + err.Error()})
	} else {
		switch {
		case len(st.Proxies) == 0:
			checks = append(checks, doctorCheck{ID: "proxy", State: "warn", Detail: "还没有代理，实例无法联网"})
		case !st.CoreAvailable:
			checks = append(checks, doctorCheck{ID: "proxy", State: "fail", Detail: "找不到随包的代理核心程序"})
		case !st.Running:
			checks = append(checks, doctorCheck{ID: "proxy", State: "warn", Detail: fmt.Sprintf("%d 个代理，代理核心未运行", len(st.Proxies))})
		default:
			checks = append(checks, doctorCheck{ID: "proxy", State: "ok", Detail: fmt.Sprintf("%d 个代理，代理核心运行中", len(st.Proxies))})
		}
	}

	if list, err := s.Instances.List(ctx); err != nil {
		checks = append(checks, doctorCheck{ID: "instances", State: "fail", Detail: "读取实例失败：" + err.Error()})
	} else {
		running, broken := 0, 0
		for _, info := range list {
			if info.StateError != "" {
				broken++
			} else if info.State.Running() {
				running++
			}
		}
		state := "ok"
		if broken > 0 {
			state = "warn"
		}
		checks = append(checks, doctorCheck{ID: "instances", State: state,
			Detail: fmt.Sprintf("共 %d 个实例，%d 个运行中，%d 个状态异常", len(list), running, broken)})
	}

	memory := cage.SampleHostMemory()
	if err := memory.StartupShortfall(); err != nil {
		checks = append(checks, doctorCheck{ID: "memory", State: "warn", Detail: err.Error()})
	} else {
		checks = append(checks, doctorCheck{ID: "memory", State: "ok", Detail: memory.Describe()})
	}

	if path, err := managedproxy.CorePath(); err != nil {
		checks = append(checks, doctorCheck{ID: "core", State: "warn", Detail: "找不到代理核心程序：" + err.Error()})
	} else {
		checks = append(checks, doctorCheck{ID: "core", State: "ok", Detail: path})
	}

	if ops, err := s.operations().list(); err != nil {
		checks = append(checks, doctorCheck{ID: "operations", State: "warn", Detail: "读取操作记录失败：" + err.Error()})
	} else {
		running := 0
		for _, op := range ops {
			if op.Running() {
				running++
			}
		}
		state, detail := "ok", "没有未完成的操作"
		if running > 0 {
			state, detail = "info", fmt.Sprintf("%d 个操作仍在进行", running)
		}
		checks = append(checks, doctorCheck{ID: "operations", State: state, Detail: detail})
	}

	if record, running := s.mcpCurrent(ctx); running {
		checks = append(checks, doctorCheck{ID: "mcp", State: "ok", Detail: record.URL})
	} else {
		checks = append(checks, doctorCheck{ID: "mcp", State: "info", Detail: "MCP 服务未启动"})
	}

	ok := true
	for _, check := range checks {
		if check.State == "fail" {
			ok = false
		}
	}
	jsonReply(w, map[string]any{"checks": checks, "ok": ok})
}
