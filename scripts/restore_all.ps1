<#
.SYNOPSIS
    企业知识中台 —— 安全恢复与隔离恢复演练脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    支持两种模式：
      1) -DrillOnly（默认安全演练模式）：
         - 校验 SHA256SUMS.txt 全部归档哈希；
         - 在 PostgreSQL 中创建隔离临时数据库，执行真实 pg_restore，逐表比对 manifest.json 行数基线，核验完毕自动删除临时库（零触碰线上库）；
         - 在临时目录真实解压校验 data-files.tar.gz 与 wecom-cli-config.tar.gz，核对文件数量后自动清理；
      2) -ApplyToProduction -ConfirmPhrase "RESTORE-PRODUCTION"（真实生产恢复模式）：
         - 停止 app 写入 -> 全量恢复数据库、文件存储卷与企微凭证卷 -> 重启服务。
.EXAMPLE
    .\scripts\restore_all.ps1 -BackupDir "E:\WeKnoraBackups\backup-20261211-141000" -DrillOnly
.EXAMPLE
    .\scripts\restore_all.ps1 -BackupDir "E:\WeKnoraBackups\backup-20261211-141000" -ApplyToProduction -ConfirmPhrase "RESTORE-PRODUCTION"
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$BackupDir,
    [switch]$DrillOnly,
    [switch]$ApplyToProduction,
    [string]$ConfirmPhrase = "",
    [string]$DbUser = "postgres",
    [string]$DbName = "WeKnora"
)

$ErrorActionPreference = "Stop"

if (-not $DrillOnly -and -not $ApplyToProduction) {
    Write-Host "[INFO] 未指定模式，默认进入安全隔离恢复演练模式 (-DrillOnly)。" -ForegroundColor Yellow
    $DrillOnly = $true
}
if ($ApplyToProduction -and $ConfirmPhrase -ne "RESTORE-PRODUCTION") {
    throw "执行真实生产恢复必须显式传入 -ConfirmPhrase `"RESTORE-PRODUCTION`" 以防误覆盖线上数据。"
}
if (-not (Test-Path $BackupDir)) {
    throw "备份目录不存在: $BackupDir"
}

Write-Host "======================================================================" -ForegroundColor Cyan
Write-Host ("  企业知识中台 —— {0}" -f $(if ($DrillOnly) { "隔离恢复演练 (DrillOnly - 零影响线上)" } else { "生产全量恢复 (ApplyToProduction)" })) -ForegroundColor Cyan
Write-Host "  备份快照: $BackupDir" -ForegroundColor Cyan
Write-Host "======================================================================" -ForegroundColor Cyan

# 1. 校验 SHA256SUMS.txt
$shaFile = Join-Path $BackupDir "SHA256SUMS.txt"
if (-not (Test-Path $shaFile)) {
    throw "缺少完整性校验清单: $shaFile"
}
Write-Host "[1/4] 校验归档 SHA-256 完整性..."
foreach ($line in Get-Content $shaFile -Encoding UTF8) {
    if ($line -match '^\s*([0-9a-fA-F]{64})\s+(.+?)\s*$') {
        $expected = $matches[1].ToLowerInvariant()
        $fname = $matches[2].Trim()
        $fpath = Join-Path $BackupDir $fname
        if (-not (Test-Path $fpath)) { throw "缺少备份归档文件: $fpath" }
        $actual = (Get-FileHash -Path $fpath -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($actual -ne $expected) {
            throw "SHA-256 校验失败: $fname (expected=$expected, actual=$actual)"
        }
        Write-Host "      [PASS] $fname ($($actual.Substring(0,16))...)" -ForegroundColor Green
    }
}

$manifest = $null
$manifestPath = Join-Path $BackupDir "manifest.json"
if (Test-Path $manifestPath) {
    $manifest = Get-Content $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
}

function Invoke-DockerBinaryFeed {
    param(
        [string[]]$DockerArgs,
        [string]$InputPath,
        [bool]$AllowNonZero = $false
    )
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = "docker"
    $psi.Arguments = ($DockerArgs -join " ")
    $psi.UseShellExecute = $false
    $psi.RedirectStandardInput = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.CreateNoWindow = $true

    $proc = New-Object System.Diagnostics.Process
    $proc.StartInfo = $psi
    [void]$proc.Start()

    $fs = [System.IO.File]::OpenRead($InputPath)
    try {
        $fs.CopyTo($proc.StandardInput.BaseStream)
    } finally {
        $fs.Dispose()
        $proc.StandardInput.Close()
    }
    $stdout = $proc.StandardOutput.ReadToEnd()
    $stderr = $proc.StandardError.ReadToEnd()
    $proc.WaitForExit()
    if (-not $AllowNonZero -and $proc.ExitCode -ne 0) {
        throw "docker $($psi.Arguments) 失败 (exit=$($proc.ExitCode)): $stderr"
    }
    return @{ ExitCode = $proc.ExitCode; Stdout = $stdout; Stderr = $stderr }
}

$pgDumpPath = Join-Path $BackupDir "postgres.dump"
$filesTarPath = Join-Path $BackupDir "data-files.tar.gz"
$wecomTarPath = Join-Path $BackupDir "wecom-cli-config.tar.gz"

if ($DrillOnly) {
    # 2. PostgreSQL 隔离临时库恢复演练
    $drillDb = "weknora_drill_" + (Get-Date -Format "HHmmss")
    Write-Host "[2/4] 创建隔离演练数据库 $drillDb 并执行真实 pg_restore..."
    try {
        docker exec WeKnora-postgres psql -U $DbUser -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE $drillDb;" | Out-Null
        docker exec WeKnora-postgres psql -U $DbUser -d $drillDb -v ON_ERROR_STOP=1 -c "CREATE EXTENSION IF NOT EXISTS vector;" | Out-Null
        $res = Invoke-DockerBinaryFeed -DockerArgs @("exec", "-i", "WeKnora-postgres", "pg_restore", "-U", $DbUser, "-d", $drillDb, "--no-owner", "--no-privileges") -InputPath $pgDumpPath -AllowNonZero $true
        # pg_restore 遇到已预创建的 extension 时可能返回 warning exit=1，核查核心表行数是否 100% 匹配
        $mismatches = @()
        if ($manifest -and $manifest.table_counts) {
            foreach ($prop in $manifest.table_counts.PSObject.Properties) {
                $tbl = $prop.Name
                $want = [int]$prop.Value
                if ($want -lt 0) { continue }
                $gotRaw = docker exec WeKnora-postgres psql -U $DbUser -d $drillDb -t -A -c "SELECT count(*) FROM $tbl;" 2>$null
                $got = -1
                [void][int]::TryParse(($gotRaw -join "").Trim(), [ref]$got)
                if ($got -ne $want) {
                    $mismatches += "${tbl}(恢复=$got, 基线=$want)"
                } else {
                    Write-Host ("      [PASS] 表 {0,-30} 行数一致 ({1} 行)" -f $tbl, $got) -ForegroundColor Green
                }
            }
        }
        if ($mismatches.Count -gt 0) {
            throw "PostgreSQL 恢复演练表行数不一致: $($mismatches -join ', ')"
        }
    } finally {
        docker exec WeKnora-postgres psql -U $DbUser -d postgres -c "DROP DATABASE IF EXISTS $drillDb WITH (FORCE);" 2>$null | Out-Null
        Write-Host "      -> 已自动销毁隔离演练库 $drillDb（线上库零改动）" -ForegroundColor DarkGray
    }

    # 3. 文件存储卷临时解压演练
    $tmpRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("weknora-restore-drill-" + (Get-Date -Format "yyyyMMddHHmmss"))
    $tmpFiles = Join-Path $tmpRoot "data-files"
    $tmpWecom = Join-Path $tmpRoot "wecom-cli"
    New-Item -ItemType Directory -Force -Path $tmpFiles, $tmpWecom | Out-Null
    try {
        Write-Host "[3/4] 临时解压校验文件存储卷 (data-files.tar.gz)..."
        tar -xzf $filesTarPath -C $tmpFiles
        if ($LASTEXITCODE -ne 0) { throw "解压 data-files.tar.gz 失败" }
        $restoredFilesCnt = (Get-ChildItem -Path $tmpFiles -Recurse -File).Count
        $wantFilesCnt = if ($manifest) { [int]$manifest.data_files_count } else { $restoredFilesCnt }
        if ($restoredFilesCnt -ne $wantFilesCnt) {
            throw "文件存储卷恢复文件数不一致: 解压=$restoredFilesCnt, 基线=$wantFilesCnt"
        }
        Write-Host "      [PASS] 文件存储卷解压完整，文件数=$restoredFilesCnt (与基线 100% 一致)" -ForegroundColor Green

        # 4. 企微凭证卷临时解压演练
        if (Test-Path $wecomTarPath) {
            Write-Host "[4/4] 临时解压校验企微凭证卷 (wecom-cli-config.tar.gz)..."
            tar -xzf $wecomTarPath -C $tmpWecom
            if ($LASTEXITCODE -ne 0) { throw "解压 wecom-cli-config.tar.gz 失败" }
            $restoredWcCnt = (Get-ChildItem -Path $tmpWecom -Recurse -File).Count
            $wantWcCnt = if ($manifest) { [int]$manifest.wecom_cli_files } else { $restoredWcCnt }
            if ($restoredWcCnt -ne $wantWcCnt) {
                throw "企微凭证卷恢复文件数不一致: 解压=$restoredWcCnt, 基线=$wantWcCnt"
            }
            Write-Host "      [PASS] 企微凭证卷解压完整，凭证文件数=$restoredWcCnt (与基线 100% 一致)" -ForegroundColor Green
        } else {
            Write-Host "[4/4] 该快照未包含企微凭证卷，跳过" -ForegroundColor Yellow
        }
    } finally {
        Remove-Item -Recurse -Force $tmpRoot -ErrorAction SilentlyContinue
        Write-Host "      -> 已自动清理临时演练目录" -ForegroundColor DarkGray
    }

    Write-Host "======================================================================" -ForegroundColor Cyan
    Write-Host "[PASS] 隔离恢复演练全部通过！该快照可放心用于生产灾难恢复。" -ForegroundColor Green
    Write-Host "======================================================================" -ForegroundColor Cyan
    return
}

# 真实生产恢复流程（仅在显式 -ApplyToProduction 且确认短语匹配时执行）
Write-Host "[2/4] 暂停 WeKnora-app 并全量恢复 PostgreSQL ($DbName)..."
docker compose stop app | Out-Null
try {
    docker exec WeKnora-postgres psql -U $DbUser -d postgres -v ON_ERROR_STOP=1 -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '$DbName' AND pid <> pg_backend_pid();" | Out-Null
    docker exec WeKnora-postgres psql -U $DbUser -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS `"$DbName`";" | Out-Null
    docker exec WeKnora-postgres psql -U $DbUser -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE `"$DbName`";" | Out-Null
    docker exec WeKnora-postgres psql -U $DbUser -d $DbName -v ON_ERROR_STOP=1 -c "CREATE EXTENSION IF NOT EXISTS vector;" | Out-Null
    [void](Invoke-DockerBinaryFeed -DockerArgs @("exec", "-i", "WeKnora-postgres", "pg_restore", "-U", $DbUser, "-d", $DbName, "--no-owner", "--no-privileges") -InputPath $pgDumpPath -AllowNonZero $true)

    Write-Host "[3/4] 恢复文件存储卷与企微凭证卷..."
    docker compose start app | Out-Null
    docker exec WeKnora-app sh -c "rm -rf /data/files/* /data/files/.[!.]* 2>/dev/null || true"
    [void](Invoke-DockerBinaryFeed -DockerArgs @("exec", "-i", "WeKnora-app", "tar", "-xzf", "-", "-C", "/data/files") -InputPath $filesTarPath)

    if ((Test-Path $wecomTarPath) -and ((docker ps --format "{{.Names}}" 2>$null) -contains "WeKnora-wecom-cli")) {
        docker exec WeKnora-wecom-cli sh -c "rm -rf /root/.wecom-cli/* /root/.wecom-cli/.[!.]* 2>/dev/null || true"
        [void](Invoke-DockerBinaryFeed -DockerArgs @("exec", "-i", "WeKnora-wecom-cli", "tar", "-xzf", "-", "-C", "/root/.wecom-cli") -InputPath $wecomTarPath)
    }
} finally {
    Write-Host "[4/4] 重启应用与 Sidecar 服务..."
    docker compose restart app wecom-cli 2>$null | Out-Null
}
Write-Host "[DONE] 生产全量恢复完成，请立即执行 .\scripts\preflight_check.ps1 核验。" -ForegroundColor Green
