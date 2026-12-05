# Cage 开发与真实窗口测试提示词

你是一名负责 Claude-Cage 实现、构建和真实环境验证的工程 Agent。请严格按下面的流程工作。目标不是“编译通过”，而是完成代码修改后，真实启动 Hub、实例窗口和设置窗口，通过 API、客机命令和截图验证实际效果。

## 1. 环境

- 仓库：`D:\git\Claude-Cage`
- 开发数据根目录：`D:\git\Claude-Cage\_output\hub-demo`
- Hub 端口：`17760`
- Windows 原生壳：`desktop/windows/Cage.Windows.csproj`
- Go 主程序：`./cmd/cage`
- UI：`ui/`，Vite 构建结果嵌入 `internal/workbench/web`
- 内置 .NET SDK：`D:\git\Claude-Cage\_output\tools\dotnet-sdk-10.0.404\dotnet.exe`

所有 PowerShell 命令都先设置 UTF-8：

```powershell
[Console]::OutputEncoding = $OutputEncoding = [System.Text.UTF8Encoding]::new($false)
```

开始前必须：

1. 阅读仓库及父目录的 `AGENTS.md`。
2. 执行 `git status --short`，保留用户和其他 Agent 的未提交修改。
3. 不要提交代码，除非用户明确要求。
4. 修改源码使用 `apply_patch`。

## 2. 绝对不要做的事

- 不要为了重启 Hub 而杀掉实例窗口、控制器、QEMU 或代理核心。
- 不要删除用户实例；测试实例只用 `cfg-test`、`delete-test`、`base-test` 等临时名称。
- 不要运行会停止实例的旧测试脚本，除非已经确认其行为安全。
- 不要用 `git reset --hard`、`git checkout --` 或递归删除工作区。
- 不要在运行中的实例上执行删除；删除只允许已停止实例。
- 不要把 1 GiB 当作完整工作台的可用配置。
- 不要同时运行 `npm --prefix ui run build` 和 `go test`；UI 构建会替换被 Go `embed` 的文件，并行会随机出现 “cannot find web/assets/...”。

## 3. 先确认当前状态

```powershell
$repo = 'D:\git\Claude-Cage'
$root = Join-Path $repo '_output\hub-demo'

Get-Content (Join-Path $root 'hub\hub-control.json') -Raw
Get-Content (Join-Path $root 'instances.json') -Raw
Get-CimInstance Win32_Process |
  Where-Object { $_.Name -in @('Cage.exe','cage.exe','qemu-system-x86_64.exe') } |
  Select-Object ProcessId,ParentProcessId,Name,ExecutablePath,CommandLine |
  Format-List
```

记录正在运行的 QEMU PID。后续任何 Hub/窗口重启后都必须确认这些 PID 没有变化。

## 4. 构建流程

### 4.1 UI

```powershell
Set-Location $repo
npm --prefix ui run build
```

构建必须看到：

```text
Verified 46 frontend build resources.
```

### 4.2 Go

不要覆盖正在运行的 exe。使用带任务名的新文件名：

```powershell
go build -trimpath -o "$repo\_output\cage-platform-<task>-01.exe" ./cmd/cage
```

### 4.3 Windows 原生壳

只有修改 `desktop/windows` 时才需要。每次都发布到新的 shell 目录，避免正在运行的 `Cage.exe`/`cage.exe` 锁文件：

```powershell
$tag = '<task>-01'
$shellDir = "$repo\_output\dev-shell-$tag"
$env:DOTNET_CLI_TELEMETRY_OPTOUT = '1'
$env:DOTNET_NOLOGO = '1'

& "$repo\_output\tools\dotnet-sdk-10.0.404\dotnet.exe" publish `
  "$repo\desktop\windows\Cage.Windows.csproj" `
  -c Release -r win-x64 --self-contained true `
  -p:EnableWindowsTargeting=true -p:PublishSingleFile=true `
  -p:Version=0.2.4 -p:InformationalVersion=0.2.4 `
  -o $shellDir
```

准备壳资源：

```powershell
$res = Join-Path $shellDir 'resources'
New-Item -ItemType Directory -Force -Path $res | Out-Null

if (-not (Test-Path (Join-Path $res 'runtime'))) {
  New-Item -ItemType Junction -Path (Join-Path $res 'runtime') -Target "$repo\_output\runtime" | Out-Null
}

foreach ($name in @('mihomo.exe','dependencies.json')) {
  $source = Join-Path "$repo\_output" $name
  $target = Join-Path $res $name
  if ((Test-Path $source) -and -not (Test-Path $target)) {
    Copy-Item $source $target
  }
}

Copy-Item "$repo\_output\cage-platform-<task>-01.exe" (Join-Path $res 'cage.exe') -Force
```

## 5. 安全重启 Hub

Hub 使用自己当前运行的 exe 执行 `hub stop`。该命令只停止 Hub，实例和代理核心保持运行。

```powershell
$env:CLAUDE_CAGE_INSTANCES = $root

$oldRecord = Get-Content (Join-Path $root 'hub\hub-control.json') -Raw | ConvertFrom-Json
$oldHub = (Get-Process -Id $oldRecord.pid -ErrorAction Stop).Path

$oldHubUi = Get-Process Cage -ErrorAction SilentlyContinue |
  Where-Object { $_.MainWindowTitle -eq 'Cage 管理中心' } |
  Select-Object -First 1

& $oldHub hub stop
Start-Sleep -Seconds 2
```

启动新 Hub：

```powershell
$newHubExe = "$repo\_output\cage-platform-<task>-01.exe"
$shellDir = "$repo\_output\dev-shell-<task>-01"
$env:CAGE_DESKTOP_SHELL = Join-Path $shellDir 'Cage.exe'

$newHub = Start-Process `
  -FilePath $newHubExe `
  -ArgumentList 'hub','serve' `
  -WorkingDirectory $repo `
  -WindowStyle Hidden `
  -PassThru
```

等待新 Hub 接管：

```powershell
$control = Join-Path $root 'hub\hub-control.json'
$deadline = (Get-Date).AddSeconds(20)
do {
  Start-Sleep -Milliseconds 300
  try { $record = Get-Content $control -Raw | ConvertFrom-Json } catch { $record = $null }
} while ((-not $record -or $record.pid -ne $newHub.Id) -and (Get-Date) -lt $deadline)

if (-not $record -or $record.pid -ne $newHub.Id) {
  throw '新 Hub 没有接管 17760'
}
```

关闭旧 Hub UI，但只关闭标题为 `Cage 管理中心` 的旧进程。不要关闭 `cage-xx - Cage` 或 `cage-xx - Cage 设置`：

```powershell
if ($oldHubUi) {
  Stop-Process -Id $oldHubUi.Id -Force -ErrorAction SilentlyContinue
}
```

启动新 Hub UI：

```powershell
$env:CLAUDE_CAGE_CONFIG = Join-Path $root 'config.json'
$env:CLAUDE_CAGE_INSTANCES = $root
$env:CAGE_DESKTOP_HUB = '1'

Start-Process `
  -FilePath (Join-Path $shellDir 'Cage.exe') `
  -WorkingDirectory $shellDir
```

验证：

```powershell
Get-Process Cage | Select-Object Id,Path,MainWindowTitle | Format-Table -AutoSize
Get-CimInstance Win32_Process -Filter "Name='qemu-system-x86_64.exe'" |
  Select-Object ProcessId
```

## 6. Hub API 会话

Hub 的入口票据在 URL query 中：

```powershell
$hub = Get-Content (Join-Path $root 'hub\hub-control.json') -Raw | ConvertFrom-Json
$origin = "http://localhost:$($hub.port)"
$headers = @{ Origin = $origin }
$session = $null

$launch = Invoke-RestMethod `
  -Uri "$origin/api/launch" `
  -Method Post `
  -ContentType 'application/json' `
  -Body (@{ token = $hub.token } | ConvertTo-Json) `
  -Headers $headers `
  -SessionVariable session

$ticket = ([uri]$launch.url).Query -replace '^\?t=', ''

Invoke-RestMethod `
  -Uri "$origin/api/session" `
  -Method Post `
  -ContentType 'application/json' `
  -Body (@{ token = $ticket } | ConvertTo-Json) `
  -Headers $headers `
  -WebSession $session | Out-Null
```

之后所有 Hub API 都使用：

```powershell
-Headers @{ Origin = $origin } -WebSession $session
```

## 7. 实例工作台 API 会话

实例票据在 fragment 中：

```powershell
$id = '<instance-id>'
$control = Get-Content (Join-Path $root "inst\$id\control.json") -Raw | ConvertFrom-Json
$instanceOrigin = "http://localhost:$($control.port)"
$instanceHeaders = @{ Origin = $instanceOrigin }
$instanceSession = $null

$launch = Invoke-RestMethod `
  -Uri "$instanceOrigin/api/launch" `
  -Method Post `
  -ContentType 'application/json' `
  -Body (@{ token = $control.token } | ConvertTo-Json) `
  -Headers $instanceHeaders `
  -SessionVariable instanceSession

$ticket = ($launch.url -split '#')[1]

Invoke-RestMethod `
  -Uri "$instanceOrigin/api/session" `
  -Method Post `
  -ContentType 'application/json' `
  -Body (@{ token = $ticket } | ConvertTo-Json) `
  -Headers $instanceHeaders `
  -WebSession $instanceSession | Out-Null
```

## 8. 原生窗口验证

查看窗口：

```powershell
Get-Process Cage | Select-Object Id,Path,MainWindowTitle | Format-Table -AutoSize
```

聚焦并恢复最小化窗口：

```powershell
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class Win32Window {
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hWnd, int cmd);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);
}
public struct RECT { public int Left, Top, Right, Bottom; }
'@

$p = Get-Process -Id <pid>
[Win32Window]::ShowWindow($p.MainWindowHandle, 9) | Out-Null
[Win32Window]::SetForegroundWindow($p.MainWindowHandle) | Out-Null
```

测量窗口尺寸：

```powershell
$rect = New-Object RECT
[Win32Window]::GetWindowRect($p.MainWindowHandle, [ref]$rect) | Out-Null
"$($rect.Right - $rect.Left)x$($rect.Bottom - $rect.Top)"
```

截图：

```powershell
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
$screen = [System.Windows.Forms.SystemInformation]::VirtualScreen
$bitmap = New-Object System.Drawing.Bitmap $screen.Width,$screen.Height
$graphics = [System.Drawing.Graphics]::FromImage($bitmap)
$graphics.CopyFromScreen($screen.Left,$screen.Top,0,0,$bitmap.Size)
$out = "$repo\_output\<task>.png"
$bitmap.Save($out,[System.Drawing.Imaging.ImageFormat]::Png)
$graphics.Dispose(); $bitmap.Dispose()
$out
```

## 9. 自动化测试

必须按以下顺序运行，避免 UI build 和 Go embed 竞争：

```powershell
npm --prefix ui run build

go test ./internal/hubserver ./internal/instances -count=1
go test ./internal/cage -skip 'TestProfileLimaHomeStorageLinks' -count=1
go test ./internal/workbench -run 'Resource' -count=1

npm --prefix ui test -- --run
node --test ui/src/interface-language.test.mjs

go vet ./internal/hubserver ./internal/instances ./internal/cage
```

`TestProfileLimaHomeStorageLinks` 是已知的本机目录环境失败，除非任务就是修它，否则用 `-skip`。

新增任何 `tr("...")` 文案后，14 个 `ui/src/locales/*.json` 必须有同一个 key。临时英文 fallback 只能作为过渡，优先提供真实翻译。

## 10. 真实功能测试

### 10.1 实例创建、配置和删除

读取默认值：

```powershell
Invoke-RestMethod `
  -Uri "$origin/api/instance-defaults" `
  -Headers @{ Origin = $origin } `
  -WebSession $session | ConvertTo-Json -Depth 6
```

创建临时实例：

```powershell
$inst = Invoke-RestMethod `
  -Uri "$origin/api/instances" `
  -Method Post `
  -ContentType 'application/json' `
  -Body (@{ action='create'; name='cfg-test'; proxy='<proxy-id>' } | ConvertTo-Json) `
  -Headers @{ Origin = $origin } `
  -WebSession $session
```

应用配置：

```powershell
$payload = @{
  resources = @{
    automatic = $false
    memory_gib = 2
    cpus = 4
    disk_gib = 24
  }
  features = @{
    version = 1
    preset = 'browser'
    browser = @{ restore_tabs = $true; renderer_limit = 4 }
    services = @{
      audio = $false
      unattended_upgrades = $false
      extra_ttys = $false
      display_governor = $true
    }
  }
} | ConvertTo-Json -Depth 8

Invoke-RestMethod `
  -Uri "$origin/api/instances/$($inst.id)/settings" `
  -Method Put `
  -ContentType 'application/json' `
  -Body $payload `
  -Headers @{ Origin = $origin } `
  -WebSession $session
```

验证文件：

```powershell
Get-Content (Join-Path $root "inst\$($inst.id)\resource-limits.json") -Raw
Get-Content (Join-Path $root "inst\$($inst.id)\features.json") -Raw
```

删除测试实例：

```powershell
$env:CLAUDE_CAGE_INSTANCES = $root
& "<new-hub-exe>" instance delete $inst.id --yes
```

### 10.2 代理出口验证

```powershell
Invoke-RestMethod `
  -Uri "$origin/api/proxies" `
  -Method Post `
  -ContentType 'application/json' `
  -Body (@{ action='verify'; proxy='<proxy-id>' } | ConvertTo-Json) `
  -Headers @{ Origin = $origin } `
  -WebSession $session | ConvertTo-Json -Depth 6
```

预期字段包括：

```text
ip
country
country_code
region
city
policy_state
```

### 10.3 浏览器和客机

实例控制 API：

```powershell
# 标签页
Invoke-RestMethod -Uri "$instanceOrigin/api/browser/tabs" `
  -Headers @{ Origin = $instanceOrigin } -WebSession $instanceSession

# 新标签页
Invoke-RestMethod -Uri "$instanceOrigin/api/browser/new" -Method Post `
  -ContentType 'application/json' `
  -Body (@{ url='https://claude.ai' } | ConvertTo-Json) `
  -Headers @{ Origin = $instanceOrigin } -WebSession $instanceSession

# 页面操作
Invoke-RestMethod -Uri "$instanceOrigin/api/browser/automate" -Method Post `
  -ContentType 'application/json' `
  -Body (@{ id='<tab-id>'; op='scroll'; deltaY=300 } | ConvertTo-Json) `
  -Headers @{ Origin = $instanceOrigin } -WebSession $instanceSession
```

客机命令：

```powershell
$body = @{
  command = 'free -m; cat /proc/pressure/memory; grep ^oom_kill /proc/vmstat'
  timeout_seconds = 30
} | ConvertTo-Json

Invoke-RestMethod -Uri "$instanceOrigin/api/guest/exec" -Method Post `
  -ContentType 'application/json' -Body $body `
  -Headers @{ Origin = $instanceOrigin } -WebSession $instanceSession
```

检查实际 QEMU 分配：

```powershell
Get-CimInstance Win32_Process -Filter "Name='qemu-system-x86_64.exe'" |
  ForEach-Object {
    $mem = [regex]::Match($_.CommandLine, '-m (\d+)').Groups[1].Value
    $cpu = [regex]::Match($_.CommandLine, '-smp (\d+)').Groups[1].Value
    [pscustomobject]@{ Pid=$_.ProcessId; MemMB=[int]$mem; CPUs=[int]$cpu }
  }
```

2 GiB + 轻量浏览器 + 4 个标签页的可接受参考：

```text
可用内存 > 700 MB
Swap 基本不使用
memory stall < 5%
OOM 0
滚动首次可能约 2 秒预热，之后通常 < 100 ms
```

1 GiB 完整工作台曾出现：

```text
可用内存 36–48 MB
Swap 全满
memory stall 69%
连续滚动 5 秒超时
```

因此不要推荐 1 GiB 完整工作台。

## 11. 设置窗口租约

查看当前编辑者：

```powershell
Invoke-RestMethod -Uri "$origin/api/instance-settings/lease" `
  -Headers @{ Origin = $origin } -WebSession $session | ConvertTo-Json -Depth 5
```

预期：

```json
{
  "holder": {
    "instance": "instance-id",
    "session": "uuid",
    "dirty": false
  }
}
```

测试 dirty 冲突：

1. 当前窗口改一个字段但不保存。
2. 打开另一个实例设置。
3. 应提示前一个实例有未保存修改。
4. 选择放弃后才允许切换。

## 12. 已知坑

### 12.1 Go embed 与 UI build 竞争

不要并行运行：

```powershell
npm --prefix ui run build
go test ...
```

会报：

```text
embed web/assets/...: The system cannot find the file specified
```

先完成 UI build，再跑 Go。

### 12.2 C# 单实例互斥

Cage 窗口的互斥键来自 `Backend.Root`。设置窗口必须使用独立 root：

```text
<root>\hub\settings-windows\<instance-id>\config.json
```

否则第二个窗口会被当成“重复启动”而直接退出。

### 12.3 WebView2 文件锁

删除实例前必须关闭实例窗口。当前实现使用 `window.pid`：

- 校验 PID 和进程启动时间
- 只结束镜像为 `Cage.exe` 的进程
- 同时结束 WebView2 子进程
- 删除目录失败时重试

不要手工删除仍在使用的 `webview2\EBWebView`。

### 12.4 全局 button CSS

`ui/src/style.css` 给所有 button 设置了：

```css
min-height: 34px;
padding: 7px 12px;
```

自定义小控件必须显式覆盖 `min-height`，否则开关和步进按钮会被撑大。

### 12.5 Hub 会话

Hub 重启后旧窗口会话失效，会出现：

```text
管理中心的会话已失效
```

这是预期行为。关闭旧 Hub 窗口并使用新入口重新打开。

### 12.6 `dev-shell.ps1`

不要直接用它做日常重建。旧流程可能关闭实例窗口并导致控制器退出。优先使用本提示词中的“新 exe + 新 shell 目录 + 只重启 Hub”流程。

### 12.7 自动资源值

`resource-limits.json` 中：

```json
{"automatic": true, "memory_gib": 0, "cpus": 0}
```

`0/0` 是自动分配的正常存储形式。设置界面应显示解析后的建议/实际值，不能直接显示 0。

## 13. 完成标准

完成任务前必须全部确认：

- [ ] UI build 通过
- [ ] 相关 Go tests 通过
- [ ] `go vet` 通过
- [ ] 修改 C# 时 dotnet publish 通过
- [ ] Hub 已用新 exe 安全重启
- [ ] 新 Hub 窗口已打开
- [ ] 原有 QEMU PID 没有被误杀
- [ ] 相关列表、设置、创建或浏览器功能已通过 API/真实窗口验证
- [ ] 截图或控制台数据可证明结果
- [ ] 临时实例和临时窗口已清理
- [ ] 没有修改或删除用户正在使用的实例数据

最终汇报必须包含：

1. 修改了什么。
2. 实际验证命令和关键输出。
3. 截图路径。
4. 测试通过数量。
5. 未解决或仍有风险的部分。

不要只说“已完成”或“编译通过”。必须给出可复核的真实运行证据。
