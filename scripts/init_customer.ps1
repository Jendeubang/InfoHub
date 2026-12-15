<#
.SYNOPSIS
    InfoHub 企业知识中台 —— 生产/客户一键交付初始化脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    基于 .env.production.example（或 .env.example）生成生产/客户专属配置：
    1) 自动锁定 INFOHUB_VERSION（读取 VERSION 文件）与 INFOHUB_IMAGE_PREFIX；
    2) 选择发行档位 (standard / enterprise / regulated) 与可选模块；
    3) 写入运行时白标信息与 HTTPS 域名/邮箱；
    4) 自动生成密码学高强度随机密钥：
       DB_PASSWORD(32)、REDIS_PASSWORD(32)、JWT_SECRET(64)、
       SYSTEM_AES_KEY(严格 32 字节)、SYSTEM_SIGNING_KEY(64)、
       ASR_AUTH_TOKEN(48)、WEKNORA_WECOM_SIDECAR_TOKEN(48)；
    5) 默认不覆盖已有文件（需传 -Force 或通过 -Output 指定新文件路径）。
.EXAMPLE
    .\scripts\init_customer.ps1 -Production -NonInteractive -BrandName "小智蜂知识中台" -KbName "小智蜂知识库" -Domain "kb.xiaozhifeng.com" -AcmeEmail "admin@xiaozhifeng.com" -Output ".\.env.production" -Force
#>
[CmdletBinding()]
param(
    [switch]$Production,
    [ValidateSet("standard", "enterprise", "regulated")]
    [string]$Edition = "",
    [string]$BrandName = "",
    [string]$KbName = "",
    [string]$Description = "",
    [string]$Copyright = "",
    [string]$SupportContact = "",
    [string]$RegistryPrefix = "infohub",
    [string]$Domain = "",
    [string]$AcmeEmail = "",
    [switch]$EnableHybridCloud,
    [switch]$DisableHybridCloud,
    [switch]$EnableWecomWorkspace,
    [switch]$DisableWecomWorkspace,
    [switch]$EnableApprovalNotify,
    [string]$CloudWhitelistDomains = "dashscope.aliyuncs.com",
    [string]$Output = "",
    [switch]$Force,
    [switch]$NonInteractive
)

$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $PSScriptRoot
$VersionFile = Join-Path $RepoRoot "VERSION"
$DefaultVersion = if (Test-Path $VersionFile) { (Get-Content $VersionFile -Raw).Trim() } else { "0.1.4" }

$ProdTemplate = Join-Path $RepoRoot ".env.production.example"
if ($Production -and (Test-Path $ProdTemplate)) {
    $TemplatePath = $ProdTemplate
    if ([string]::IsNullOrWhiteSpace($Output)) {
        $Output = Join-Path $RepoRoot ".env.production"
    }
} else {
    $TemplatePath = Join-Path $RepoRoot ".env.example"
    if ([string]::IsNullOrWhiteSpace($Output)) {
        $Output = Join-Path $RepoRoot ".env"
    }
}

if (-not (Test-Path $TemplatePath)) {
    throw "未找到模板文件: $TemplatePath"
}

if ((Test-Path $Output) -and (-not $Force)) {
    throw "目标文件已存在: $Output。为防止覆盖现有配置，请使用 -Force 覆盖，或通过 -Output 指定新文件路径（如 .\.env.production）。"
}

function New-RandomHex {
    param([int]$ByteLength = 24)
    $bytes = New-Object byte[] $ByteLength
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try {
        $rng.GetBytes($bytes)
    } finally {
        $rng.Dispose()
    }
    return ([System.BitConverter]::ToString($bytes) -replace "-", "").ToLowerInvariant()
}

function Set-EnvKey {
    param(
        [System.Collections.Generic.List[string]]$Lines,
        [string]$Key,
        [string]$Value
    )
    $pattern = "^\s*#?\s*$([regex]::Escape($Key))\s*="
    for ($i = 0; $i -lt $Lines.Count; $i++) {
        if ($Lines[$i] -match $pattern) {
            $Lines[$i] = "$Key=$Value"
            return
        }
    }
    $Lines.Add("$Key=$Value")
}

$useHybrid = if ($DisableHybridCloud) { $false } elseif ($EnableHybridCloud) { $true } else { $true }
$useWorkspace = if ($DisableWecomWorkspace) { $false } elseif ($EnableWecomWorkspace) { $true } else { $true }
$useNotify = if ($PSBoundParameters.ContainsKey("EnableApprovalNotify")) { [bool]$EnableApprovalNotify } else { $true }

if (-not $NonInteractive) {
    Write-Host "============================================================" -ForegroundColor Cyan
    Write-Host "  InfoHub 企业知识中台 —— 生产/客户交付初始化向导 (v$DefaultVersion)" -ForegroundColor Cyan
    Write-Host "============================================================" -ForegroundColor Cyan

    if ([string]::IsNullOrWhiteSpace($Edition)) {
        $inEd = Read-Host "1. 选择发行档位 [standard / enterprise / regulated] (默认: enterprise)"
        $Edition = if ([string]::IsNullOrWhiteSpace($inEd)) { "enterprise" } else { $inEd.Trim().ToLowerInvariant() }
    }
    if ($Edition -notin @("standard", "enterprise", "regulated")) {
        throw "非法档位: $Edition（仅支持 standard / enterprise / regulated）"
    }

    if ([string]::IsNullOrWhiteSpace($BrandName)) {
        $inBrand = Read-Host "2. 产品品牌名称 (默认: InfoHub)"
        $BrandName = if ([string]::IsNullOrWhiteSpace($inBrand)) { "InfoHub" } else { $inBrand.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($KbName)) {
        $inKb = Read-Host "3. 知识库品牌名称 (默认: InfoHub 知识库)"
        $KbName = if ([string]::IsNullOrWhiteSpace($inKb)) { "InfoHub 知识库" } else { $inKb.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($Description)) {
        $inDesc = Read-Host "4. 站点描述 (默认: InfoHub 企业知识中台与智能问答助手)"
        $Description = if ([string]::IsNullOrWhiteSpace($inDesc)) { "InfoHub 企业知识中台与智能问答助手" } else { $inDesc.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($Domain)) {
        $Domain = (Read-Host "5. 公网 HTTPS 域名 (如 kb.xiaozhifeng.com，暂不配回车跳过)").Trim()
    }
    if (-not [string]::IsNullOrWhiteSpace($Domain) -and [string]::IsNullOrWhiteSpace($AcmeEmail)) {
        $inMail = Read-Host "6. HTTPS 证书通知邮箱 (默认: admin@$Domain)"
        $AcmeEmail = if ([string]::IsNullOrWhiteSpace($inMail)) { "admin@$Domain" } else { $inMail.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($Copyright)) {
        $Copyright = Read-Host "7. 版权声明 (可选，直接回车跳过)"
    }
    if ([string]::IsNullOrWhiteSpace($SupportContact)) {
        $SupportContact = Read-Host "8. 技术支持联系方式 (可选，回车跳过)"
    }
    if (-not $PSBoundParameters.ContainsKey("EnableHybridCloud") -and -not $PSBoundParameters.ContainsKey("DisableHybridCloud")) {
        $ans = Read-Host "9. 是否解锁非敏感数据云端 API 通道? [Y/n]"
        $useHybrid = -not ($ans -match "^[nN]")
    }
    if (-not $PSBoundParameters.ContainsKey("EnableWecomWorkspace") -and -not $PSBoundParameters.ContainsKey("DisableWecomWorkspace")) {
        $ans = Read-Host "10. 是否启用「企微会议纪要与微盘自动同步」插件? [Y/n]"
        $useWorkspace = -not ($ans -match "^[nN]")
    }
    if (-not $PSBoundParameters.ContainsKey("EnableApprovalNotify")) {
        $ans = Read-Host "11. 是否启用「文档审批与双人复核企微主动通知」? [Y/n]"
        $useNotify = -not ($ans -match "^[nN]")
    }
} else {
    if ([string]::IsNullOrWhiteSpace($Edition)) { $Edition = "enterprise" }
    if ([string]::IsNullOrWhiteSpace($BrandName)) { $BrandName = "InfoHub" }
    if ([string]::IsNullOrWhiteSpace($KbName)) { $KbName = "InfoHub 知识库" }
    if ([string]::IsNullOrWhiteSpace($Description)) { $Description = "InfoHub 企业知识中台与智能问答助手" }
    if (-not [string]::IsNullOrWhiteSpace($Domain) -and [string]::IsNullOrWhiteSpace($AcmeEmail)) {
        $AcmeEmail = "admin@$Domain"
    }
}

# 生成高强度密钥（注意：SYSTEM_AES_KEY 必须严格 32 字节 = 16 bytes hex）
$dbPassword = New-RandomHex 16
$redisPassword = New-RandomHex 16
$jwtSecret = New-RandomHex 32
$systemAesKey = New-RandomHex 16
$systemSigningKey = New-RandomHex 32
$asrToken = New-RandomHex 24
$sidecarToken = New-RandomHex 24

$rawLines = [System.IO.File]::ReadAllLines($TemplatePath, [System.Text.UTF8Encoding]::new($false))
$lines = New-Object System.Collections.Generic.List[string]
foreach ($l in $rawLines) { $lines.Add($l) }

$ssrfExtra = "searxng,qdrant,milvus,weaviate,doris-fe,doris-be,minio,host.docker.internal,openws.work.weixin.qq.com,qyapi.weixin.qq.com,api.meeting.qq.com,asr,wecom-cli"
if (-not [string]::IsNullOrWhiteSpace($CloudWhitelistDomains)) {
    $ssrfExtra = "$ssrfExtra,$CloudWhitelistDomains"
}

$regClean = $RegistryPrefix.TrimEnd("/")

$updates = [ordered]@{
    "INFOHUB_IMAGE_PREFIX"               = $regClean
    "INFOHUB_VERSION"                    = $DefaultVersion
    "WEKNORA_VERSION"                    = $DefaultVersion
    "INFOHUB_EDITION"                    = $Edition
    "WEKNORA_EDITION"                    = $Edition
    "TZ"                                 = "Asia/Shanghai"
    "GIN_MODE"                           = "release"
    "DISABLE_REGISTRATION"               = "true"
    "DB_PASSWORD"                        = $dbPassword
    "REDIS_PASSWORD"                     = $redisPassword
    "JWT_SECRET"                         = $jwtSecret
    "SYSTEM_AES_KEY"                     = $systemAesKey
    "SYSTEM_SIGNING_KEY"                 = $systemSigningKey
    "FEATURE_OPEN_API_ENABLED"           = "true"
    "FEATURE_LEXIANG_SYNC_ENABLED"       = "false"
    "FEATURE_IMAGE_SEARCH_ENABLED"       = "false"
    "FEATURE_WECOM_WORKSPACE_ENABLED"    = $(if ($useWorkspace) { "true" } else { "false" })
    "WEKNORA_APPROVAL_NOTIFY_ENABLED"    = $(if ($useNotify) { "true" } else { "false" })
    "HYBRID_CLOUD_EGRESS_ENABLED"        = $(if ($useHybrid) { "true" } else { "false" })
    "INFOHUB_BRAND_NAME"                 = $BrandName
    "INFOHUB_BRAND_KB_NAME"              = $KbName
    "INFOHUB_BRAND_PAGE_TITLE"           = $BrandName
    "INFOHUB_BRAND_DESCRIPTION"          = $Description
    "INFOHUB_BRAND_COPYRIGHT"            = $Copyright
    "INFOHUB_BRAND_SUPPORT_CONTACT"      = $SupportContact
    "ASR_AUTH_TOKEN"                     = $asrToken
    "ASR_PRELOAD_MODEL"                  = "true"
    "WEKNORA_WECOM_SIDECAR_URL"          = "http://wecom-cli:8766"
    "WEKNORA_WECOM_SIDECAR_TOKEN"        = $sidecarToken
    "WECOM_SIDECAR_TOKEN"                = $sidecarToken
    "WEKNORA_CHAT_CAPTURE_BRIDGE_URL"    = "http://wecom-cli:8766"
    "WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"  = $sidecarToken
    "SSRF_WHITELIST_EXTRA"               = $ssrfExtra
}

if (-not [string]::IsNullOrWhiteSpace($Domain)) {
    $updates["INFOHUB_DOMAIN"] = $Domain
    $updates["ACME_EMAIL"] = $AcmeEmail
    $updates["WECOM_OAUTH_REDIRECT_URI"] = "https://$Domain/api/v1/ext/wecom/oauth/callback"
}

foreach ($entry in $updates.GetEnumerator()) {
    Set-EnvKey -Lines $lines -Key $entry.Key -Value $entry.Value
}

$outDir = Split-Path -Parent $Output
if (-not [string]::IsNullOrWhiteSpace($outDir) -and (-not (Test-Path $outDir))) {
    New-Item -ItemType Directory -Force -Path $outDir | Out-Null
}
[System.IO.File]::WriteAllLines($Output, $lines, [System.Text.UTF8Encoding]::new($false))

Write-Host ""
Write-Host "[OK] 生产交付配置文件已生成: $Output" -ForegroundColor Green
Write-Host "  - 镜像版本  : ${regClean}/infohub-*:${DefaultVersion} (Edition=$Edition)"
Write-Host "  - 强密钥状态: DB(32) / Redis(32) / JWT(64) / SYSTEM_AES_KEY(32字节) / SIGNING_KEY(64) / ASR(48) / Sidecar(48)"
if (-not [string]::IsNullOrWhiteSpace($Domain)) {
    Write-Host "  - HTTPS域名 : https://$Domain (ACME_EMAIL=$AcmeEmail)"
}
Write-Host "  - 重要提醒  : 请立即妥善备份 SYSTEM_AES_KEY，切勿提交到 Git！" -ForegroundColor Yellow
Write-Host "  - 启动命令  : 上传到服务器重命名为 .env 后执行 docker compose -f docker-compose.yml -f docker-compose.https.yml --profile asr --profile wecom-cli up -d" -ForegroundColor Cyan
