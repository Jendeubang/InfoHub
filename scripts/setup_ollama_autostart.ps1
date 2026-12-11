<#
.SYNOPSIS
    企业知识中台 —— 宿主机 Ollama 开机自启注册与健康守护脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    将宿主机 Ollama 以 OLLAMA_HOST=0.0.0.0:11434 注册为 Windows 开机/登录自启计划任务，
    确保 Docker 容器重启或服务器重启后始终可通过 http://host.docker.internal:11434 访问本地模型。
    内置单实例检测，若 11434 端口已在监听则静默退出，绝不重复拉起进程。
.EXAMPLE
    .\scripts\setup_ollama_autostart.ps1 -Install
.EXAMPLE
    .\scripts\setup_ollama_autostart.ps1 -CheckOnly
#>
[CmdletBinding()]
param(
    [switch]$Install,
    [switch]$Uninstall,
    [switch]$RunGuard,
    [switch]$CheckOnly,
    [string]$TaskName = "WeKnora-Ollama-AutoStart",
    [string]$OllamaHost = "0.0.0.0:11434",
    [string]$OllamaExe = ""
)

$ErrorActionPreference = "Stop"

function Resolve-OllamaBinary {
    param([string]$Preferred)
    if ($Preferred -and (Test-Path $Preferred)) { return $Preferred }
    $cmd = Get-Command ollama.exe -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $candidates = @(
        (Join-Path $env:LOCALAPPDATA "Programs\Ollama\ollama.exe"),
        "C:\Program Files\Ollama\ollama.exe"
    )
    foreach ($p in $candidates) {
        if (Test-Path $p) { return $p }
    }
    throw "未找到 ollama.exe，请先安装 Ollama 或通过 -OllamaExe 指定绝对路径。"
}

function Test-OllamaListening {
    try {
        $resp = Invoke-RestMethod -Uri "http://127.0.0.1:11434/api/tags" -TimeoutSec 3
        return ($null -ne $resp)
    } catch {
        return $false
    }
}

if ($Uninstall) {
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
    Write-Host "[OK] 已卸载开机自启任务: $TaskName" -ForegroundColor Green
    return
}

if ($RunGuard) {
    if (Test-OllamaListening) {
        return
    }
    $exe = Resolve-OllamaBinary $OllamaExe
    [Environment]::SetEnvironmentVariable("OLLAMA_HOST", $OllamaHost, "Process")
    Start-Process -FilePath $exe -ArgumentList "serve" -WindowStyle Hidden
    return
}

if ($CheckOnly) {
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    $online = Test-OllamaListening
    $envHost = [Environment]::GetEnvironmentVariable("OLLAMA_HOST", "User")
    Write-Host ("Task={0} | State={1} | OLLAMA_HOST(User)={2} | Online={3}" -f $(if ($task) { $task.TaskName } else { "MISSING" }), $(if ($task) { $task.State } else { "NONE" }), $envHost, $online)
    if (-not $task -or -not $online) { exit 1 }
    exit 0
}

if ($Install -or (-not $Uninstall -and -not $RunGuard -and -not $CheckOnly)) {
    $exe = Resolve-OllamaBinary $OllamaExe
    # 持久化用户级 OLLAMA_HOST 环境变量，供重启后任何方式启动的 Ollama 继承
    [Environment]::SetEnvironmentVariable("OLLAMA_HOST", $OllamaHost, "User")

    $scriptPath = $MyInvocation.MyCommand.Path
    $argList = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$scriptPath`" -RunGuard -OllamaHost `"$OllamaHost`" -OllamaExe `"$exe`""
    $action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument $argList
    $triggerLogon = New-ScheduledTaskTrigger -AtLogOn
    $triggerBoot = New-ScheduledTaskTrigger -AtStartup
    $settings = New-ScheduledTaskSettingsSet `
        -AllowStartIfOnBatteries `
        -DontStopIfGoingOnBatteries `
        -StartWhenAvailable `
        -RestartCount 3 `
        -RestartInterval (New-TimeSpan -Minutes 1) `
        -ExecutionTimeLimit ([TimeSpan]::Zero)

    Register-ScheduledTask `
        -TaskName $TaskName `
        -Action $action `
        -Trigger @($triggerLogon, $triggerBoot) `
        -Settings $settings `
        -Description "WeKnora 企业知识中台宿主机 Ollama (0.0.0.0:11434) 开机自启与健康守护" `
        -Force | Out-Null

    Write-Host "[OK] 已注册 Ollama 开机自启计划任务: $TaskName (OLLAMA_HOST=$OllamaHost, Binary=$exe)" -ForegroundColor Green
    if (-not (Test-OllamaListening)) {
        Write-Host "[INFO] 当前 Ollama 未监听，立即拉起..." -ForegroundColor Yellow
        [Environment]::SetEnvironmentVariable("OLLAMA_HOST", $OllamaHost, "Process")
        Start-Process -FilePath $exe -ArgumentList "serve" -WindowStyle Hidden
        Start-Sleep -Seconds 2
    }
    Write-Host ("[OK] Ollama 当前在线状态: {0}" -f (Test-OllamaListening)) -ForegroundColor Green
}
