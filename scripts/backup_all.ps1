<#
.SYNOPSIS
    企业知识中台 —— 全量定时备份脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    每次运行创建一个时间戳快照目录（默认 E:\WeKnoraBackups\backup-YYYYMMDD-HHmmss），备份三大核心资产：
      1) PostgreSQL 数据库（pg_dump -Fc 压缩归档 -> postgres.dump）；
      2) 文件存储卷（WeKnora-app:/data/files -> data-files.tar.gz）；
      3) 企微 Sidecar 凭证卷（WeKnora-wecom-cli:/root/.wecom-cli -> wecom-cli-config.tar.gz）；
    并生成 manifest.json（含关键表行数基线）与 SHA256SUMS.txt 完整性校验清单，按保留天数自动清理旧备份。
.EXAMPLE
    .\scripts\backup_all.ps1
.EXAMPLE
    .\scripts\backup_all.ps1 -BackupRoot "E:\WeKnoraBackups" -RetentionDays 14 -InstallSchedule -ScheduleTime "02:30"
#>
[CmdletBinding()]
param(
    [string]$BackupRoot = "E:\WeKnoraBackups",
    [int]$RetentionDays = 14,
    [string]$DbUser = "postgres",
    [string]$DbName = "WeKnora",
    [switch]$InstallSchedule,
    [string]$ScheduleTime = "02:30",
    [string]$TaskName = "WeKnora-DailyBackup",
    [string]$AlertEndpoint = "http://127.0.0.1:8080/api/v1/ext/ops/notify-alert",
    [switch]$NotifyOnSuccess
)

$ErrorActionPreference = "Stop"

function Get-RepoEnvValue {
    param([string]$Key)
    $envVal = [Environment]::GetEnvironmentVariable($Key)
    if ($envVal) { return $envVal.Trim() }
    $repoRoot = Split-Path -Parent (Split-Path -Parent $MyInvocation.ScriptName)
    if (-not $repoRoot) { $repoRoot = (Get-Location).Path }
    $envPath = Join-Path $repoRoot ".env"
    if (Test-Path $envPath) {
        foreach ($line in Get-Content $envPath -Encoding UTF8) {
            if ($line -match "^\s*$([regex]::Escape($Key))\s*=\s*(.+?)\s*$") {
                return $matches[1].Trim().Trim('"').Trim("'")
            }
        }
    }
    return ""
}

function Send-BackupOpsAlert {
    param(
        [string]$Level,
        [string]$Title,
        [string]$Detail,
        [string]$ActionHint
    )
    try {
        $tok = Get-RepoEnvValue "WEKNORA_WECOM_SIDECAR_TOKEN"
        if (-not $tok) { $tok = Get-RepoEnvValue "WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN" }
        if (-not $tok) { return }
        $payload = @{
            level       = $Level
            category    = "backup"
            title       = $Title
            detail      = $Detail
            action_hint = $ActionHint
        } | ConvertTo-Json -Compress
        $bytes = [System.Text.Encoding]::UTF8.GetBytes($payload)
        Invoke-RestMethod -Uri $AlertEndpoint -Method Post -Headers @{ "X-Ops-Token" = $tok } -ContentType "application/json; charset=utf-8" -Body $bytes -TimeoutSec 8 | Out-Null
    } catch {
        Write-Warning "[Alert] 发送企微运维告警失败: $($_.Exception.Message)"
    }
}

if ($InstallSchedule) {
    $scriptPath = $MyInvocation.MyCommand.Path
    $argList = "-NoProfile -ExecutionPolicy Bypass -File `"$scriptPath`" -BackupRoot `"$BackupRoot`" -RetentionDays $RetentionDays -DbUser `"$DbUser`" -DbName `"$DbName`""
    $action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument $argList
    $trigger = New-ScheduledTaskTrigger -Daily -At $ScheduleTime
    $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
    Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings -Description "WeKnora 企业知识中台每日全量备份 (PostgreSQL + 文件存储卷 + 企微凭证卷)" -Force | Out-Null
    Write-Host "[OK] 已注册 Windows 每日定时备份任务: $TaskName (每日 $ScheduleTime 执行，保留 $RetentionDays 天 -> $BackupRoot)" -ForegroundColor Green
    return
}

$ts = Get-Date -Format "yyyyMMdd-HHmmss"
$snapDir = Join-Path $BackupRoot "backup-$ts"
New-Item -ItemType Directory -Force -Path $snapDir | Out-Null

function Invoke-DockerBinaryCapture {
    param(
        [string[]]$DockerArgs,
        [string]$OutputPath
    )
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = "docker"
    $psi.Arguments = ($DockerArgs -join " ")
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.CreateNoWindow = $true

    $proc = New-Object System.Diagnostics.Process
    $proc.StartInfo = $psi
    [void]$proc.Start()

    $fs = [System.IO.File]::Open($OutputPath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write)
    try {
        $proc.StandardOutput.BaseStream.CopyTo($fs)
    } finally {
        $fs.Dispose()
    }
    $stderr = $proc.StandardError.ReadToEnd()
    $proc.WaitForExit()
    if ($proc.ExitCode -ne 0) {
        throw "docker $($psi.Arguments) 失败 (exit=$($proc.ExitCode)): $stderr"
    }
}

Write-Host "======================================================================" -ForegroundColor Cyan
Write-Host "  企业知识中台 —— 开始执行全量备份 -> $snapDir" -ForegroundColor Cyan
Write-Host "======================================================================" -ForegroundColor Cyan

try {
# 1. PostgreSQL 逻辑备份 (custom 压缩格式)
$pgDumpPath = Join-Path $snapDir "postgres.dump"
Write-Host "[1/4] 备份 PostgreSQL ($DbName)..."
Invoke-DockerBinaryCapture -DockerArgs @("exec", "WeKnora-postgres", "pg_dump", "-U", $DbUser, "-d", $DbName, "--format=custom", "--no-owner", "--no-privileges") -OutputPath $pgDumpPath
$pgSize = (Get-Item $pgDumpPath).Length
if ($pgSize -le 0) { throw "PostgreSQL 备份文件为空" }
Write-Host ("      -> postgres.dump ({0:N2} KB)" -f ($pgSize / 1KB)) -ForegroundColor Green

# 采集关键业务表行数基线用于恢复一致性核对
$tableCounts = [ordered]@{}
foreach ($tbl in @("knowledge_bases", "knowledges", "chunks", "doc_lifecycle", "wecom_workspace_sync_items", "chat_capture_period_archives", "observability_traces")) {
    $cntOut = docker exec WeKnora-postgres psql -U $DbUser -d $DbName -t -A -c "SELECT count(*) FROM $tbl;" 2>$null
    $cnt = 0
    if ($LASTEXITCODE -eq 0 -and [int]::TryParse(($cntOut -join "").Trim(), [ref]$cnt)) {
        $tableCounts[$tbl] = $cnt
    } else {
        $tableCounts[$tbl] = -1
    }
}

# 2. 文件存储卷备份 (WeKnora-app:/data/files)
$filesTarPath = Join-Path $snapDir "data-files.tar.gz"
Write-Host "[2/4] 备份文件存储卷 (WeKnora-app:/data/files)..."
Invoke-DockerBinaryCapture -DockerArgs @("exec", "WeKnora-app", "tar", "-czf", "-", "-C", "/data/files", ".") -OutputPath $filesTarPath
$filesSize = (Get-Item $filesTarPath).Length
$filesCountRaw = docker exec WeKnora-app sh -c "find /data/files -type f 2>/dev/null | wc -l" 2>$null
$filesCount = 0
[void][int]::TryParse(($filesCountRaw -join "").Trim(), [ref]$filesCount)
Write-Host ("      -> data-files.tar.gz ({0:N2} KB, 文件数={1})" -f ($filesSize / 1KB), $filesCount) -ForegroundColor Green

# 3. 企微 Sidecar 凭证卷备份 (WeKnora-wecom-cli:/root/.wecom-cli)
$wecomTarPath = Join-Path $snapDir "wecom-cli-config.tar.gz"
$wecomBackedUp = $false
$wecomFileCount = 0
$wecomRunning = (docker ps --format "{{.Names}}" 2>$null) -contains "WeKnora-wecom-cli"
if ($wecomRunning) {
    Write-Host "[3/4] 备份企微凭证卷 (WeKnora-wecom-cli:/root/.wecom-cli)..."
    Invoke-DockerBinaryCapture -DockerArgs @("exec", "WeKnora-wecom-cli", "tar", "-czf", "-", "-C", "/root/.wecom-cli", ".") -OutputPath $wecomTarPath
    $wecomSize = (Get-Item $wecomTarPath).Length
    $wcRaw = docker exec WeKnora-wecom-cli sh -c "find /root/.wecom-cli -type f 2>/dev/null | wc -l" 2>$null
    [void][int]::TryParse(($wcRaw -join "").Trim(), [ref]$wecomFileCount)
    $wecomBackedUp = $true
    Write-Host ("      -> wecom-cli-config.tar.gz ({0:N2} KB, 文件数={1})" -f ($wecomSize / 1KB), $wecomFileCount) -ForegroundColor Green
} else {
    Write-Host "[3/4] 跳过企微凭证卷（容器 WeKnora-wecom-cli 未运行）" -ForegroundColor Yellow
}

# 4. 生成 manifest.json 与 SHA256SUMS.txt
Write-Host "[4/4] 生成完整性校验清单与清理过期备份..."
$artifactNames = @("postgres.dump", "data-files.tar.gz")
if ($wecomBackedUp) { $artifactNames += "wecom-cli-config.tar.gz" }

$shaLines = New-Object System.Collections.Generic.List[string]
$hashes = [ordered]@{}
foreach ($name in $artifactNames) {
    $full = Join-Path $snapDir $name
    $h = (Get-FileHash -Path $full -Algorithm SHA256).Hash.ToLowerInvariant()
    $hashes[$name] = $h
    $shaLines.Add("$h  $name")
}
[System.IO.File]::WriteAllLines((Join-Path $snapDir "SHA256SUMS.txt"), $shaLines, [System.Text.UTF8Encoding]::new($false))

$manifest = [ordered]@{
    created_at       = (Get-Date).ToString("o")
    db_name          = $DbName
    db_user          = $DbUser
    table_counts     = $tableCounts
    data_files_count = $filesCount
    wecom_cli_backed = $wecomBackedUp
    wecom_cli_files  = $wecomFileCount
    sha256           = $hashes
}
[System.IO.File]::WriteAllText((Join-Path $snapDir "manifest.json"), ($manifest | ConvertTo-Json -Depth 5), [System.Text.UTF8Encoding]::new($false))

# 按保留天数清理过期备份目录
if ($RetentionDays -gt 0) {
    $cutoff = (Get-Date).AddDays(-$RetentionDays)
    $expired = Get-ChildItem -Path $BackupRoot -Directory -Filter "backup-*" | Where-Object { $_.LastWriteTime -lt $cutoff }
    foreach ($dir in $expired) {
        Remove-Item -Recurse -Force $dir.FullName
        Write-Host "      -> 已清理过期备份: $($dir.Name)" -ForegroundColor DarkGray
    }
}

Write-Host "======================================================================" -ForegroundColor Cyan
Write-Host "[DONE] 全量备份完成: $snapDir" -ForegroundColor Green
Write-Host "       可立即运行隔离恢复演练: .\scripts\restore_all.ps1 -BackupDir `"$snapDir`" -DrillOnly" -ForegroundColor Cyan
Write-Host "======================================================================" -ForegroundColor Cyan

if ($NotifyOnSuccess) {
    Send-BackupOpsAlert -Level "info" -Title "每日全量备份成功" -Detail "快照目录: $snapDir | PG=$([math]::Round($pgSize/1KB,1))KB | 文件卷=${filesCount}个 | 企微凭证=${wecomFileCount}个" -ActionHint "无需人工处理，建议每月执行一次 -DrillOnly 恢复演练。"
}
} catch {
    $errMsg = $_.Exception.Message
    Send-BackupOpsAlert -Level "critical" -Title "每日全量定时备份失败" -Detail "目标目录: $snapDir | 异常信息: $errMsg" -ActionHint "请立即登录宿主机检查磁盘剩余空间、Docker 容器状态并手动重试 .\scripts\backup_all.ps1。"
    throw
}
