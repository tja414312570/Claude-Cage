package proxyhub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// ---- verifying an exit ----

// Verification is what an exit looks like from the internet now.
type Verification struct {
	IP          string                     `json:"ip"`
	Country     string                     `json:"country,omitempty"`
	CountryCode string                     `json:"country_code,omitempty"`
	Region      string                     `json:"region,omitempty"`
	City        string                     `json:"city,omitempty"`
	Timezone    string                     `json:"timezone,omitempty"`
	Network     *exitpolicy.NetworkDetails `json:"network,omitempty"`
	CheckedAt   time.Time                  `json:"checked_at"`
	// CountryState is passed, failed or unknown: mainland China exits and
	// exits whose country cannot be confirmed never pass.
	CountryState   string `json:"country_state"`
	CountryMessage string `json:"country_message,omitempty"`
	// PolicyState is the exit's IP rule applied to this observation;
	// "unbound" when no rule was saved for the exit's node yet.
	PolicyState   string `json:"policy_state"`
	PolicyMessage string `json:"policy_message,omitempty"`
	LocationError string `json:"location_error,omitempty"`
}

// echoServices return the caller's public IPv4 address. Each is reached only
// through the exit.
var echoServices = []string{
	"https://ipv4.icanhazip.com/",
	"https://checkip.amazonaws.com/",
	"https://api.ipify.org/",
	"https://1.1.1.1/cdn-cgi/trace",
}

func exitIP(ctx context.Context, client *http.Client) (string, error) {
	var failures []string
	for _, endpoint := range echoServices {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		ip, err := echo(ctx, client, endpoint)
		if err == nil {
			return ip, nil
		}
		failures = append(failures, err.Error())
	}
	return "", fmt.Errorf("经这个代理查询出口 IP 失败（%s）", strings.Join(failures, "；"))
}

func echo(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	host := req.URL.Hostname()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%s 超时", host)
		}
		return "", fmt.Errorf("%s 无法连接", host)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode != 200 {
		return "", fmt.Errorf("%s 返回 HTTP %d", host, res.StatusCode)
	}
	text := strings.TrimSpace(string(body))
	for _, line := range strings.Split(text, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
			text = v
		}
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(text))
	if err != nil || !addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return "", fmt.Errorf("%s 没有返回公网 IPv4", host)
	}
	return addr.String(), nil
}

// exitMeasureGroup shares one in-flight measurement per exit, so two pages
// asking for the same exit at the same time measure it once.
var exitMeasureGroup singleflight.Group

// VerifyExit measures an exit's public IPv4 address and its location through
// the exit itself, and applies the exit's IP rule to it. It changes no proxy
// setting, and keeps what it found for proxy_exits to reuse.
func (h *Hub) VerifyExit(ctx context.Context, selector string) (Verification, error) {
	return h.verifyExitShared(ctx, selector)
}

// verifyExitShared measures an exit and remembers the result. The measurement
// outlives the request that started it, because its result is cached for every
// page; a page going away does not throw the measurement away.
func (h *Hub) verifyExitShared(ctx context.Context, selector string) (Verification, error) {
	s, err := h.Load()
	if err != nil {
		return Verification{}, err
	}
	l, err := findProxy(s, selector)
	if err != nil {
		return Verification{}, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	v, err, _ := exitMeasureGroup.Do(l.ID, func() (any, error) {
		v, err := h.measureExit(ctx, l.ID)
		h.rememberExit(l.ID, v, err)
		return v, err
	})
	if err != nil {
		return Verification{}, err
	}
	return v.(Verification), nil
}

func (h *Hub) measureExit(ctx context.Context, selector string) (Verification, error) {
	s, err := h.Load()
	if err != nil {
		return Verification{}, err
	}
	l, err := findProxy(s, selector)
	if err != nil {
		return Verification{}, err
	}
	if err := s.ListenerProblem(l); err != nil {
		return Verification{}, fmt.Errorf("代理“%s”现在不能使用：%w", l.Name, err)
	}
	if !h.running(ctx, s) {
		return Verification{}, errors.New("代理核心没有运行，请先启动核心")
	}
	client, err := exitClient(l, 20*time.Second)
	if err != nil {
		return Verification{}, err
	}
	defer client.CloseIdleConnections()
	ip, err := exitIP(ctx, client)
	if err != nil {
		return Verification{}, err
	}
	v := Verification{IP: ip, CheckedAt: time.Now().UTC()}
	loc, locErr := exitpolicy.LookupWithOptions(ctx, client, netip.MustParseAddr(ip).AsSlice(), exitpolicy.LookupOptions{})
	var observed *exitpolicy.Location
	if locErr == nil {
		loc.IP, loc.CheckedAt = ip, v.CheckedAt
		observed = &loc
		v.Country, v.CountryCode, v.Region, v.City, v.Timezone, v.Network = loc.Country, loc.CountryCode, loc.Region, loc.City, loc.Timezone, loc.Network
	} else {
		v.LocationError = locErr.Error()
	}
	state, message := exitpolicy.CheckExitCountry(ip, observed)
	v.CountryState, v.CountryMessage = string(state), message
	if policy, saved := l.ExitPolicy(); saved {
		state, message = policy.Evaluate(ip, observed)
		v.PolicyState, v.PolicyMessage = string(state), message
	} else {
		v.PolicyState = "unbound"
	}
	return v, nil
}

// ---- connections ----

// Connection is one connection the core carries now.
type Connection struct {
	ID       string    `json:"id"`
	Exit     string    `json:"exit"`
	ExitID   string    `json:"exit_id"`
	Host     string    `json:"host"`
	Port     string    `json:"port"`
	Network  string    `json:"network"`
	Chain    []string  `json:"chain"`
	Upload   int64     `json:"upload"`
	Download int64     `json:"download"`
	Start    time.Time `json:"start"`
}

// Connections lists what the core carries, optionally for one exit, newest
// first and at most 200.
type Connections struct {
	Running     bool         `json:"running"`
	Upload      int64        `json:"upload_total"`
	Download    int64        `json:"download_total"`
	Connections []Connection `json:"connections"`
	Total       int          `json:"total"`
}

// Connections reads the core's connections. Hosts are what instances asked
// for; they are shown only here, on this computer.
func (h *Hub) Connections(ctx context.Context, exit string) (Connections, error) {
	out := Connections{Connections: []Connection{}}
	s, err := h.Load()
	if err != nil {
		return out, err
	}
	filter := ""
	if exit != "" {
		l, err := findProxy(s, exit)
		if err != nil {
			return out, err
		}
		filter = l.ID
	}
	if !h.running(ctx, s) {
		return out, nil
	}
	out.Running = true
	var raw struct {
		Upload      int64 `json:"uploadTotal"`
		Download    int64 `json:"downloadTotal"`
		Connections []struct {
			ID       string    `json:"id"`
			Upload   int64     `json:"upload"`
			Download int64     `json:"download"`
			Start    time.Time `json:"start"`
			Chains   []string  `json:"chains"`
			Metadata struct {
				Network     string `json:"network"`
				Host        string `json:"host"`
				IP          string `json:"destinationIP"`
				Port        string `json:"destinationPort"`
				InboundName string `json:"inboundName"`
			} `json:"metadata"`
		} `json:"connections"`
	}
	if err := managedproxy.API(ctx, h.Profile(), "GET", "/connections", nil, &raw); err != nil {
		return out, fmt.Errorf("无法读取代理核心的连接：%w", err)
	}
	out.Upload, out.Download = raw.Upload, raw.Download
	for _, c := range raw.Connections {
		id := strings.TrimPrefix(c.Metadata.InboundName, "listen-")
		if filter != "" && id != filter {
			continue
		}
		l, _ := s.FindListener(id)
		host := c.Metadata.Host
		if host == "" {
			host = c.Metadata.IP
		}
		conn := Connection{ID: c.ID, Exit: l.Name, ExitID: id, Host: host, Port: c.Metadata.Port, Network: c.Metadata.Network, Upload: c.Upload, Download: c.Download, Start: c.Start, Chain: []string{}}
		for _, name := range c.Chains {
			conn.Chain = append(conn.Chain, coreProxyName(s, name))
		}
		out.Connections = append(out.Connections, conn)
	}
	out.Total = len(out.Connections)
	// Newest first.
	for i, j := 0, len(out.Connections)-1; i < j; i, j = i+1, j-1 {
		out.Connections[i], out.Connections[j] = out.Connections[j], out.Connections[i]
	}
	if len(out.Connections) > 200 {
		out.Connections = out.Connections[:200]
	}
	return out, nil
}

// coreProxyName is the node name behind a core proxy name: an exit's hop
// ("L<exit>-<hop>"), a member of its relay group ("L<exit>-<hop>-<node>"),
// or a library node.
func coreProxyName(s managedproxy.Store, name string) string {
	if n := nodeName(s, name); n != "" {
		return n
	}
	if rest, ok := strings.CutPrefix(name, "L"); ok && len(rest) > 10 && rest[8] == '-' {
		l, found := s.FindListener(rest[:8])
		hopText, member, _ := strings.Cut(rest[9:], "-")
		hop, err := strconv.Atoi(hopText)
		if found && err == nil {
			if member != "" {
				if n := nodeName(s, member); n != "" {
					return n
				}
			}
			if hops, err := s.ListenerRoute(l); err == nil && hop < len(hops) {
				if hops[hop].Relay != nil {
					return "自动切换组"
				}
				return nodeName(s, hops[hop].NodeID)
			}
		}
	}
	return name
}

// ---- diagnostics ----

// Diagnostics are the checks of the shared core, as plain lines.
type Diagnostics struct {
	Lines    []string `json:"lines"`
	Problems []string `json:"problems"`
}

// Diagnostics checks the core, its network interface and every exit. It
// shows no node credential, subscription address or raw core log line.
func (h *Hub) Diagnostics(ctx context.Context) (Diagnostics, error) {
	d := Diagnostics{Lines: []string{}, Problems: []string{}}
	s, err := h.Load()
	if err != nil {
		return d, err
	}
	add := func(line string) { d.Lines = append(d.Lines, line) }
	problem := func(line string) { d.Problems = append(d.Problems, line) }
	if path, err := managedproxy.CorePath(); err != nil {
		problem(err.Error())
	} else {
		add("代理核心：" + filepath.Base(path))
	}
	add("实例公网 UDP、IPv6、ICMP：阻断")
	add("代理基础设施 DNS：" + strings.Join(s.NodeResolvers(), "、") + "（本机网络，只解析节点服务器）")
	add(fmt.Sprintf("节点：%d 个来源，%d 个节点", len(s.Sources), s.Count()))
	physical, physicalErr := managedproxy.PhysicalInterface(ctx)
	if physicalErr != nil {
		problem("无法确定本机物理网卡：" + physicalErr.Error())
	} else {
		add("本机物理网卡：" + physical)
	}
	if len(s.Listeners) == 0 {
		add("代理核心：没有代理，未运行")
	} else if stage := managedproxy.RunningStage(ctx, h.Profile(), s); stage != "" {
		problem("代理核心未就绪（" + stage + "）；使用这些代理的实例保持断网，不会直连")
	} else {
		var version struct {
			Version string `json:"version"`
		}
		_ = managedproxy.API(ctx, h.Profile(), "GET", "/version", nil, &version)
		add("代理核心运行中 " + version.Version)
		config := filepath.Join(managedproxy.Dir(h.Profile()), "config.yaml")
		if bound, err := managedproxy.BoundInterface(config); err == nil && bound != "" {
			add("核心出站绑定网卡：" + bound)
			if physicalErr == nil && bound != physical {
				problem("核心绑定的网卡（" + bound + "）不是当前物理网卡（" + physical + "），请重启代理核心")
			}
		}
	}
	for _, l := range s.Listeners {
		if err := s.ListenerProblem(l); err != nil {
			problem(fmt.Sprintf("代理“%s”（端口 %d）拒绝所有连接：%s", l.Name, l.Port, err))
			continue
		}
		hops, _ := s.ListenerRoute(l)
		kind := "单节点"
		if len(hops) > 1 {
			kind = fmt.Sprintf("%d 跳代理链", len(hops))
		}
		rule := "出口规则尚未绑定，首次检查时绑定"
		if p, saved := l.ExitPolicy(); saved {
			rule = "出口规则：" + policySummary(p)
		}
		add(fmt.Sprintf("代理“%s”：端口 %d，%s，最终出口 %s；%s", l.Name, l.Port, kind, nodeName(s, l.Node), rule))
	}
	for _, src := range s.Sources {
		if src.Error != "" {
			problem(fmt.Sprintf("来源“%s”上次更新失败（%s）：%s", src.Name, src.Attempted.Local().Format("2006-01-02 15:04"), src.Error))
		}
	}
	return d, nil
}

func policySummary(p exitpolicy.Policy) string {
	if p.Mode == "static" {
		if p.IP == "" {
			return "静态 IP（待绑定）"
		}
		return "静态 IP " + p.IP
	}
	switch p.Scope {
	case "any":
		return "动态 IP，不限地区"
	case "city":
		return "动态 IP，同一城市 " + strings.Trim(p.CountryCode+" "+p.Region+" "+p.City, " ")
	case "region":
		return "动态 IP，同一州／省 " + strings.Trim(p.CountryCode+" "+p.Region, " ")
	}
	return "动态 IP，同一国家／地区 " + p.CountryCode
}
