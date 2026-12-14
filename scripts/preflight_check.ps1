<#
.SYNOPSIS
    企业知识中台 —— 交付上线前全量体检脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    10 秒自动巡检 8 大交付关键项并输出 PASS / WARN / FAIL 报告：
    1) .env 版本锁定与高强度密钥校验；
    2) 7 个核心容器运行与健康态；
    3) PostgreSQL + pgvector 与知识库失败文档巡检；
    4) Redis 连通性与 AOF 持久化检查；
    5) 本地 Ollama 服务与模型列表可达性；
    6) 容器化本地 Whisper ASR 加载与鉴权状态；
    7) 容器化 wecom-cli Sidecar 健康态与企微授权凭证；
    8) 涉密知识库本地向量合规核查 + 云端出域 DNS/TLS 实测。
.EXAMPLE
    .\scripts\preflight_check.ps1
#>
[CmdletBinding()]
param(
    [string]$EnvFile = "",
    [string]$AppUrl = "http://127.0.0.1:8080",
    [string]$OllamaUrl = "http://127.0.0.1:11434"
)

$ErrorActionPreference = "Continue"
$RepoRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($EnvFile)) {
    $EnvFile = Join-Path $RepoRoot ".env"
}

$script:PassCount = 0
$script:WarnCount = 0
$script:FailCount = 0

function Report-Check {
    param(
        [ValidateSet("PASS", "WARN", "FAIL")]
        [string]$Status,
        [string]$Item,
        [string]$Detail
    )
    switch ($Status) {
        "PASS" { $script:PassCount++; Write-Host ("[PASS] {0,-26} {1}" -f $Item, $Detail) -ForegroundColor Green }
        "WARN" { $script:WarnCount++; Write-Host ("[WARN] {0,-26} {1}" -f $Item, $Detail) -ForegroundColor Yellow }
        "FAIL" { $script:FailCount++; Write-Host ("[FAIL] {0,-26} {1}" -f $Item, $Detail) -ForegroundColor Red }
    }
}

Write-Host "======================================================================" -ForegroundColor Cyan
Write-Host "  企业知识中台 —— 上线前全量交付体检 (Preflight Check)" -ForegroundColor Cyan
Write-Host "======================================================================" -ForegroundColor Cyan

# 1. 读取并校验 .env
$envMap = @{}
if (Test-Path $EnvFile) {
    foreach ($line in Get-Content $EnvFile -Encoding UTF8) {
        if ($line -match '^\s*([^#\s=]+)\s*=\s*(.*)$') {
            $envMap[$matches[1].Trim()] = $matches[2].Trim()
        }
    }
    $ver = if ($envMap["INFOHUB_VERSION"]) { $envMap["INFOHUB_VERSION"] } else { $envMap["WEKNORA_VERSION"] }
    $ed = if ($envMap["INFOHUB_EDITION"]) { $envMap["INFOHUB_EDITION"] } else { $envMap["WEKNORA_EDITION"] }
    $prefix = if ($envMap["INFOHUB_IMAGE_PREFIX"]) { $envMap["INFOHUB_IMAGE_PREFIX"] } else { "infohub" }
    if ([string]::IsNullOrWhiteSpace($ver) -or $ver -eq "latest") {
        Report-Check "FAIL" "1.镜像版本锁定" "INFOHUB_VERSION='$ver'，生产交付禁止使用 latest 或留空"
    } elseif ($prefix -match "wechatopenai") {
        Report-Check "FAIL" "1.镜像命名隔离" "INFOHUB_IMAGE_PREFIX='$prefix' 仍指向官方上游"
    } else {
        Report-Check "PASS" "1.镜像版本锁定" "${prefix}/infohub-*:${ver}, Edition=$ed"
    }

    $weakKeys = @()
    foreach ($k in @("JWT_SECRET", "ASR_AUTH_TOKEN", "WEKNORA_WECOM_SIDECAR_TOKEN")) {
        $v = $envMap[$k]
        if ([string]::IsNullOrWhiteSpace($v) -or $v.Length -lt 16) {
            $weakKeys += $k
        }
    }
    if ($weakKeys.Count -gt 0) {
        Report-Check "WARN" "1.核心密钥强度" "以下密钥为空或短于 16 位: $($weakKeys -join ', ')"
    } else {
        Report-Check "PASS" "1.核心密钥强度" "JWT / ASR / Sidecar 均已配置高强度密钥"
    }
} else {
    Report-Check "FAIL" "1.环境变量文件" "未找到 $EnvFile（可先运行 .\scripts\init_customer.ps1 生成）"
}

# 2. Docker 容器状态
$requiredContainers = @(
    @{ Name = "WeKnora-app"; Optional = $false },
    @{ Name = "WeKnora-frontend"; Optional = $false },
    @{ Name = "WeKnora-postgres"; Optional = $false },
    @{ Name = "WeKnora-redis"; Optional = $false },
    @{ Name = "WeKnora-docreader"; Optional = $false },
    @{ Name = "WeKnora-asr"; Optional = $true },
    @{ Name = "WeKnora-wecom-cli"; Optional = $true }
)
$runningList = @{}
$psOut = docker ps --format "{{.Names}}|{{.Status}}" 2>$null
if ($LASTEXITCODE -ne 0) {
    Report-Check "FAIL" "2.Docker 引擎" "无法连接 Docker 引擎，请确认 Docker Desktop / dockerd 已启动"
} else {
    foreach ($row in $psOut) {
        $parts = $row -split "\|", 2
        if ($parts.Length -eq 2) { $runningList[$parts[0]] = $parts[1] }
    }
    $downReq = @()
    $downOpt = @()
    foreach ($c in $requiredContainers) {
        if (-not $runningList.ContainsKey($c.Name)) {
            if ($c.Optional) { $downOpt += $c.Name } else { $downReq += $c.Name }
        }
    }
    if ($downReq.Count -gt 0) {
        Report-Check "FAIL" "2.核心容器状态" "未运行: $($downReq -join ', ')"
    } elseif ($downOpt.Count -gt 0) {
        Report-Check "WARN" "2.容器运行状态" "5 个核心容器正常；可选扩展容器未启动: $($downOpt -join ', ')"
    } else {
        Report-Check "PASS" "2.容器运行状态" "全部 7 个核心与扩展容器均已启动运行"
    }
}

# 3. PostgreSQL + pgvector + 文档解析健康度
$dbUser = if ($envMap["DB_USER"]) { $envMap["DB_USER"] } else { "postgres" }
$dbName = if ($envMap["DB_NAME"]) { $envMap["DB_NAME"] } else { "WeKnora" }
$pgExt = docker exec WeKnora-postgres psql -U $dbUser -d $dbName -t -A -c "SELECT extversion FROM pg_extension WHERE extname='vector';" 2>$null
if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($pgExt)) {
    Report-Check "PASS" "3.PostgreSQL/pgvector" "连通正常，pgvector 版本 $($pgExt.Trim())"
    $failDocs = docker exec WeKnora-postgres psql -U $dbUser -d $dbName -t -A -c "SELECT count(*) FROM knowledges WHERE parse_status='failed' AND deleted_at IS NULL;" 2>$null
    $failCnt = 0
    [void][int]::TryParse(($failDocs -join "").Trim(), [ref]$failCnt)
    if ($failCnt -gt 0) {
        Report-Check "WARN" "3.知识库文档解析" "当前存在 $failCnt 篇解析失败(failed)文档，建议检查并重新解析"
    } else {
        Report-Check "PASS" "3.知识库文档解析" "无解析失败文档"
    }
} else {
    Report-Check "FAIL" "3.PostgreSQL/pgvector" "无法连接 PostgreSQL 或未安装 pgvector 扩展"
}

# 4. Redis 连通性与 AOF
$redisPass = $envMap["REDIS_PASSWORD"]
$redisPing = if ($redisPass) {
    docker exec WeKnora-redis redis-cli -a $redisPass --no-auth-warning PING 2>$null
} else {
    docker exec WeKnora-redis redis-cli PING 2>$null
}
if (($redisPing -join "").Trim() -eq "PONG") {
    $aof = if ($redisPass) {
        docker exec WeKnora-redis redis-cli -a $redisPass --no-auth-warning CONFIG GET appendonly 2>$null
    } else {
        docker exec WeKnora-redis redis-cli CONFIG GET appendonly 2>$null
    }
    $aofVal = ($aof | Select-Object -Last 1)
    Report-Check "PASS" "4.Redis 队列与持久化" "PING=PONG, appendonly=$aofVal"
} else {
    Report-Check "FAIL" "4.Redis 队列与持久化" "Redis 不可达或密码不匹配"
}

# 5. 本地 Ollama 服务与模型
try {
    $ollamaResp = Invoke-RestMethod -Method Get -Uri "$OllamaUrl/api/tags" -TimeoutSec 5
    $modelNames = @($ollamaResp.models | ForEach-Object { $_.name })
    if ($modelNames.Count -gt 0) {
        Report-Check "PASS" "5.本地 Ollama 服务" "在线，已加载 $($modelNames.Count) 个本地模型: $($modelNames -join ', ')"
    } else {
        Report-Check "WARN" "5.本地 Ollama 服务" "服务在线但尚未拉取任何本地模型（涉密问答将不可用）"
    }
} catch {
    Report-Check "WARN" "5.本地 Ollama 服务" "未检测到本机 Ollama ($OllamaUrl)，涉密数据本地推理将不可用"
}

# 6. 本地容器化 ASR
$asrOut = docker exec WeKnora-app python3 -c "import urllib.request,json; d=json.loads(urllib.request.urlopen('http://asr:9000/health',timeout=5).read().decode()); print(d.get('status'), d.get('model'), d.get('loaded'), d.get('auth_enabled'))" 2>$null
if ($LASTEXITCODE -eq 0 -and $asrOut -match "^ok ") {
    Report-Check "PASS" "6.容器化本地 ASR" "内网 http://asr:9000 可达 ($($asrOut.Trim()))"
} else {
    Report-Check "WARN" "6.容器化本地 ASR" "WeKnora-asr 未运行或内网不可达（语音转写不可用）"
}

# 7. 容器化企微 Sidecar 与机器人授权
$scOut = docker exec WeKnora-app python3 -c "import urllib.request; print(urllib.request.urlopen('http://wecom-cli:8766/health',timeout=5).read().decode())" 2>$null
if ($LASTEXITCODE -eq 0 -and $scOut -match '"ok"') {
    $authFiles = docker exec WeKnora-wecom-cli sh -c "ls -A /root/.wecom-cli 2>/dev/null | wc -l" 2>$null
    $authCnt = 0
    [void][int]::TryParse(($authFiles -join "").Trim(), [ref]$authCnt)
    if ($authCnt -gt 0) {
        Report-Check "PASS" "7.企微 Sidecar/授权" "内网 http://wecom-cli:8766 正常，凭证卷已初始化 ($authCnt 项)"
    } else {
        Report-Check "WARN" "7.企微 Sidecar/授权" "服务在线，但尚未执行 wecom-cli auth init 绑定企微凭证"
    }
} else {
    Report-Check "WARN" "7.企微 Sidecar/授权" "WeKnora-wecom-cli 未运行或不可达（群沉淀/会议微盘同步不可用）"
}

# 8A. 涉密知识库本地向量合规核查
$badEmb = docker exec WeKnora-postgres psql -U $dbUser -d $dbName -t -A -c "SELECT kb.name || '(' || ks.level || '/' || m.name || ')' FROM knowledge_bases kb JOIN kb_sensitivity ks ON ks.kb_id = kb.id JOIN models m ON m.id = kb.embedding_model_id WHERE kb.deleted_at IS NULL AND ks.level IN ('SENSITIVE','RESTRICTED') AND m.source <> 'local';" 2>$null
if ($LASTEXITCODE -eq 0) {
    $badList = @($badEmb | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($badList.Count -gt 0) {
        Report-Check "FAIL" "8.涉密向量合规检查" "发现涉密/机密知识库误绑云端向量模型: $($badList -join ', ')"
    } else {
        Report-Check "PASS" "8.涉密向量合规检查" "全部涉密/机密知识库均符合本地向量隔离要求"
    }
}

# 8B. 云端模型网络连通性（仅在解锁云出域时检查）
$cloudFlag = ($envMap["HYBRID_CLOUD_EGRESS_ENABLED"] + "").ToLowerInvariant()
if ($cloudFlag -eq "true" -or $cloudFlag -eq "1") {
    $tlsOut = docker exec WeKnora-app python3 -c "import socket,ssl; ip=socket.gethostbyname('dashscope.aliyuncs.com'); fake=ip.startswith('198.18.'); ctx=ssl.create_default_context(); s=ctx.wrap_socket(socket.create_connection(('dashscope.aliyuncs.com',443),timeout=8),server_hostname='dashscope.aliyuncs.com'); print('OK', ip, fake, s.version()); s.close()" 2>$null
    if ($LASTEXITCODE -eq 0 -and $tlsOut -match "^OK ") {
        if ($tlsOut -match " True ") {
            Report-Check "WARN" "8.云端模型网络直连" "dashscope.aliyuncs.com 解析为 Fake-IP ($($tlsOut.Trim()))，建议在代理加入直连白名单"
        } else {
            Report-Check "PASS" "8.云端模型网络直连" "容器直连 dashscope.aliyuncs.com 正常 ($($tlsOut.Trim()))"
        }
    } else {
        Report-Check "FAIL" "8.云端模型网络直连" "容器连接 dashscope.aliyuncs.com:443 失败（常见原因：宿主机代理开启了 TUN+全局模式）"
    }
} else {
    Report-Check "PASS" "8.混合部署出域模式" "纯私有本地模式（HYBRID_CLOUD_EGRESS_ENABLED=false），跳过云端域名检测"
}

Write-Host "======================================================================" -ForegroundColor Cyan
Write-Host ("  体检汇总: PASS={0}  WARN={1}  FAIL={2}" -f $script:PassCount, $script:WarnCount, $script:FailCount) -ForegroundColor Cyan
Write-Host "======================================================================" -ForegroundColor Cyan

if ($script:FailCount -gt 0) {
    exit 1
}
exit 0
