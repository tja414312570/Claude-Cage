param(
  [string]$Root = "",
  [string]$ShellDir = "",
  [string]$HubExe = "",
  [string]$Dotnet = "",
  [switch]$SkipBuild,
  [switch]$NoHubRestart
)

$ErrorActionPreference = "Stop"
[Console]::OutputEncoding = $OutputEncoding = [System.Text.UTF8Encoding]::new($false)

$repo = Split-Path -Parent $PSScriptRoot
if (-not $Root) { $Root = Join-Path $repo "_output\hub-demo" }
if (-not $ShellDir) { $ShellDir = Join-Path $repo "_output\dev-shell-src" }
if (-not $HubExe) { $HubExe = Join-Path $repo "_output\cage-platform-clean-vnc.exe" }
$baseShellDir = $ShellDir

function Find-Dotnet {
  param([string]$Preferred)
  $candidates = @()
  if ($Preferred) { $candidates += $Preferred }
  $candidates += (Join-Path $repo "_output\tools\dotnet-sdk-10.0.404\dotnet.exe")
  $candidates += "dotnet"
  foreach ($candidate in $candidates) {
    if ($candidate -eq "dotnet") {
      $command = Get-Command dotnet -ErrorAction SilentlyContinue
      if ($command) { return $command.Source }
    } elseif (Test-Path -LiteralPath $candidate) {
      return $candidate
    }
  }
  throw "找不到 .NET SDK。请把 SDK 解压到 _output\tools\dotnet-sdk-10.0.404，或用 -Dotnet 指定 dotnet.exe。"
}

function Test-ShellDirInUse {
  param([string]$Dir)
  $prefix = [IO.Path]::GetFullPath($Dir).TrimEnd('\') + '\'
  return [bool](Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
    Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase) } |
    Select-Object -First 1)
}

# A running backend locks its image. Reuse the default directory only when
# nothing runs from it; otherwise alternate between two sibling run trees so
# a rebuild never has to stop the VM to replace cage.exe.
function Select-ShellDir {
  param([string]$Base)
  if (-not (Test-ShellDirInUse $Base)) { return $Base }
  foreach ($suffix in @("a", "b")) {
    $candidate = "$Base-$suffix"
    if (-not (Test-ShellDirInUse $candidate)) { return $candidate }
  }
  return "$Base-$([DateTime]::Now.ToString('MMddHHmmss'))"
}

function Build-DevShell {
  param([string]$Repo, [string]$Output, [string]$ResourceDir, [string]$DotnetPath)
  New-Item -ItemType Directory -Force -Path $Output | Out-Null
  New-Item -ItemType Directory -Force -Path $ResourceDir | Out-Null

  # Rebuild the interface first: the Go program embeds internal/workbench/web.
  Push-Location (Join-Path $Repo "ui")
  try {
    $npm = Get-Command npm -ErrorAction SilentlyContinue
    if ($npm) {
      & $npm.Source run build
    } else {
      & node ./node_modules/vite/bin/vite.js build
    }
    if ($LASTEXITCODE -ne 0) { throw "构建 Cage 界面失败" }
  } finally {
    Pop-Location
  }

  # The Hub and the window's backend are the same Go program. Build once,
  # then place the same image in both places so they can never disagree.
  & go build -trimpath -o $script:HubExe ./cmd/cage
  if ($LASTEXITCODE -ne 0) { throw "构建 Cage Go 内核失败" }

  $env:DOTNET_CLI_TELEMETRY_OPTOUT = "1"
  $env:DOTNET_NOLOGO = "1"
  & $DotnetPath publish (Join-Path $Repo "desktop\windows\Cage.Windows.csproj") `
    -c Release -r win-x64 --self-contained true `
    -p:EnableWindowsTargeting=true -p:PublishSingleFile=true `
    -p:Version=0.2.4 -p:InformationalVersion=0.2.4 `
    -o $Output
  if ($LASTEXITCODE -ne 0) { throw "构建 Cage 原生壳失败" }

  Copy-Item -LiteralPath $script:HubExe -Destination (Join-Path $ResourceDir "cage.exe") -Force
}

function Ensure-Resources {
  param([string]$Repo, [string]$ResourceDir)
  New-Item -ItemType Directory -Force -Path $ResourceDir | Out-Null
  $runtimeSource = Join-Path $Repo "_output\runtime"
  $runtimeTarget = Join-Path $ResourceDir "runtime"
  if (-not (Test-Path -LiteralPath $runtimeTarget) -and (Test-Path -LiteralPath $runtimeSource)) {
    New-Item -ItemType Junction -Path $runtimeTarget -Target $runtimeSource | Out-Null
  }
  foreach ($name in @("mihomo.exe", "dependencies.json")) {
    $source = Join-Path $Repo ("_output\" + $name)
    $target = Join-Path $ResourceDir $name
    if ((-not (Test-Path -LiteralPath $target)) -and (Test-Path -LiteralPath $source)) {
      Copy-Item -LiteralPath $source -Destination $target -Force
    }
  }
}

function Stop-DevHub {
  if (-not (Test-Path -LiteralPath $HubExe)) { return }
  & $HubExe mcp stop 2>$null | Out-Null
  & $HubExe hub stop 2>$null | Out-Null
}

function Start-DevHub {
  # The Hub passes CAGE_DESKTOP_SHELL to every instance window it launches.
  Start-Process -FilePath $HubExe -ArgumentList "hub", "serve" -WorkingDirectory $repo -WindowStyle Hidden
}

function Stop-DevWindows {
  # Only windows and their desktop gateways are replaced. Workload
  # controllers, host agents, QEMU and the instances stay running.
  Get-CimInstance Win32_Process -Filter "Name = 'Cage.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.ExecutablePath -and $_.ExecutablePath -like (Join-Path $repo "_output\dev-shell*") } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  Get-CimInstance Win32_Process -Filter "Name = 'cage.exe'" -ErrorAction SilentlyContinue |
    Where-Object {
      $_.ExecutablePath -and $_.ExecutablePath -like (Join-Path $repo "_output\dev-shell*\resources\*") -and
      $_.CommandLine -match '\bserve-desktop\b'
    } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  Start-Sleep -Milliseconds 300
}

$env:CLAUDE_CAGE_INSTANCES = $Root

if (-not $NoHubRestart) {
  # A running Hub locks its own image. Stop it before rebuilding the binary.
  Stop-DevHub
}
if (-not $SkipBuild) {
  Stop-DevWindows
  $ShellDir = Select-ShellDir $baseShellDir
}

$resourceDir = Join-Path $ShellDir "resources"
$shell = Join-Path $ShellDir "Cage.exe"
$shellBackend = Join-Path $resourceDir "cage.exe"
$env:CAGE_DESKTOP_SHELL = $shell

if (-not $SkipBuild) {
  $dotnetPath = Find-Dotnet -Preferred $Dotnet
  Build-DevShell -Repo $repo -Output $ShellDir -ResourceDir $resourceDir -DotnetPath $dotnetPath
}
Ensure-Resources -Repo $repo -ResourceDir $resourceDir
if (-not (Test-Path -LiteralPath $shell)) { throw "Cage 原生壳不存在：$shell" }
if (-not (Test-Path -LiteralPath $shellBackend)) { throw "Cage 内核不存在：$shellBackend" }

if (-not $NoHubRestart) {
  Start-Sleep -Milliseconds 400
  Start-DevHub
}

# The main window is global management. Instance workbenches are separate
# windows launched by the Hub's instance actions.
Remove-Item Env:CLAUDE_CAGE_CONFIG -ErrorAction SilentlyContinue
$env:CAGE_DESKTOP_HUB = "1"
Stop-DevWindows
Start-Process -FilePath $shell -WorkingDirectory $ShellDir
Write-Output "Cage source shell started on global management (Hub)."
Write-Output "ShellDir=$ShellDir"
