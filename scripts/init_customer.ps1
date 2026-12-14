<#
.SYNOPSIS
    企业知识中台 —— 客户一键交付初始化脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    基于 .env.example 生成客户专属 .env 配置：
    1) 自动锁定 WEKNORA_VERSION=0.9.0；
    2) 选择发行档位 (standard / enterprise / regulated) 与可选模块；
    3) 写入零代码运行时白标信息；
    4) 自动生成密码学高强度随机密钥 (DB_PASSWORD / REDIS_PASSWORD / JWT_SECRET / ASR_AUTH_TOKEN / WEKNORA_WECOM_SIDECAR_TOKEN)；
    5) 默认不覆盖已有 .env（需传 -Force 或通过 -Output 指定独立交付文件路径）。
.EXAMPLE
    .\scripts\init_customer.ps1
.EXAMPLE
    .\scripts\init_customer.ps1 -Edition enterprise -BrandName "星辰知识助手" -KbName "星辰知识库" -EnableWecomWorkspace -EnableHybridCloud -Output ".\.env.customer"
#>
[CmdletBinding()]
param(
    [ValidateSet("standard", "enterprise", "regulated")]
    [string]$Edition = "",
    [string]$BrandName = "",
    [string]$KbName = "",
    [string]$Description = "",
    [string]$Copyright = "",
    [string]$SupportContact = "",
    [switch]$EnableHybridCloud,
    [switch]$EnableWecomWorkspace,
    [switch]$EnableApprovalNotify,
    [string]$CloudWhitelistDomains = "dashscope.aliyuncs.com",
    [string]$Output = "",
    [switch]$Force,
    [switch]$NonInteractive
)

$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $PSScriptRoot
$TemplatePath = Join-Path $RepoRoot ".env.example"
if (-not (Test-Path $TemplatePath)) {
    throw "未找到模板文件: $TemplatePath"
}

if ([string]::IsNullOrWhiteSpace($Output)) {
    $Output = Join-Path $RepoRoot ".env"
}

if ((Test-Path $Output) -and (-not $Force)) {
    throw "目标文件已存在: $Output。为防止覆盖现有配置，请使用 -Force 覆盖，或通过 -Output 指定新文件路径（如 .\.env.customer）。"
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

if (-not $NonInteractive) {
    Write-Host "============================================================" -ForegroundColor Cyan
    Write-Host "  企业知识中台 —— 客户一键交付初始化向导 (v0.9.0)" -ForegroundColor Cyan
    Write-Host "============================================================" -ForegroundColor Cyan

    if ([string]::IsNullOrWhiteSpace($Edition)) {
        $inEd = Read-Host "1. 选择发行档位 [standard / enterprise / regulated] (默认: enterprise)"
        $Edition = if ([string]::IsNullOrWhiteSpace($inEd)) { "enterprise" } else { $inEd.Trim().ToLowerInvariant() }
    }
    if ($Edition -notin @("standard", "enterprise", "regulated")) {
        throw "非法档位: $Edition（仅支持 standard / enterprise / regulated）"
    }

    if ([string]::IsNullOrWhiteSpace($BrandName)) {
        $inBrand = Read-Host "2. 产品品牌名称 (默认: 企业知识助手)"
        $BrandName = if ([string]::IsNullOrWhiteSpace($inBrand)) { "企业知识助手" } else { $inBrand.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($KbName)) {
        $inKb = Read-Host "3. 知识库品牌名称 (默认: 企业知识库)"
        $KbName = if ([string]::IsNullOrWhiteSpace($inKb)) { "企业知识库" } else { $inKb.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($Description)) {
        $inDesc = Read-Host "4. 站点描述 (默认: 企业知识中台与智能问答助手)"
        $Description = if ([string]::IsNullOrWhiteSpace($inDesc)) { "企业知识中台与智能问答助手" } else { $inDesc.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($Copyright)) {
        $Copyright = Read-Host "5. 版权声明 (可选，直接回车跳过)"
    }
    if ([string]::IsNullOrWhiteSpace($SupportContact)) {
        $SupportContact = Read-Host "6. 技术支持联系方式 (可选，如 IT支持群/邮箱，回车跳过)"
    }
    if (-not $PSBoundParameters.ContainsKey("EnableHybridCloud")) {
        $ans = Read-Host "7. 是否解锁非敏感数据云端 API 通道 (HYBRID_CLOUD_EGRESS_ENABLED)? [y/N]"
        if ($ans -match "^[yY]") { $EnableHybridCloud = $true }
    }
    if (-not $PSBoundParameters.ContainsKey("EnableWecomWorkspace")) {
        $ans = Read-Host "8. 是否启用「企微会议纪要与微盘自动同步」插件? [Y/n]"
        if ([string]::IsNullOrWhiteSpace($ans) -or $ans -match "^[yY]") { $EnableWecomWorkspace = $true }
    }
    if (-not $PSBoundParameters.ContainsKey("EnableApprovalNotify")) {
        $ans = Read-Host "9. 是否启用「文档审批与双人复核企微主动通知」? [Y/n]"
        if ([string]::IsNullOrWhiteSpace($ans) -or $ans -match "^[yY]") { $EnableApprovalNotify = $true }
    }
} else {
    if ([string]::IsNullOrWhiteSpace($Edition)) { $Edition = "enterprise" }
    if ([string]::IsNullOrWhiteSpace($BrandName)) { $BrandName = "InfoHub" }
    if ([string]::IsNullOrWhiteSpace($KbName)) { $KbName = "InfoHub 知识库" }
    if ([string]::IsNullOrWhiteSpace($Description)) { $Description = "InfoHub 企业知识中台与智能问答助手" }
}

$dbPassword = New-RandomHex 16
$redisPassword = New-RandomHex 16
$jwtSecret = New-RandomHex 32
$asrToken = New-RandomHex 24
$sidecarToken = New-RandomHex 24

$rawLines = [System.IO.File]::ReadAllLines($TemplatePath, [System.Text.UTF8Encoding]::new($false))
$lines = New-Object System.Collections.Generic.List[string]
foreach ($l in $rawLines) { $lines.Add($l) }

$ssrfExtra = "searxng,qdrant,milvus,weaviate,doris-fe,doris-be,minio,host.docker.internal,openws.work.weixin.qq.com,qyapi.weixin.qq.com,asr,wecom-cli"
if (-not [string]::IsNullOrWhiteSpace($CloudWhitelistDomains)) {
    $ssrfExtra = "$ssrfExtra,$CloudWhitelistDomains"
}

$updates = [ordered]@{
    "WEKNORA_VERSION"                    = "0.9.0"
    "TZ"                                 = "Asia/Shanghai"
    "DB_PASSWORD"                        = $dbPassword
    "REDIS_PASSWORD"                     = $redisPassword
    "JWT_SECRET"                         = $jwtSecret
    "INFOHUB_EDITION"                    = $Edition
    "WEKNORA_EDITION"                    = $Edition
    "FEATURE_OPEN_API_ENABLED"           = "true"
    "FEATURE_LEXIANG_SYNC_ENABLED"       = "false"
    "FEATURE_IMAGE_SEARCH_ENABLED"       = "false"
    "FEATURE_WECOM_WORKSPACE_ENABLED"    = $(if ($EnableWecomWorkspace) { "true" } else { "false" })
    "WEKNORA_APPROVAL_NOTIFY_ENABLED"    = $(if ($EnableApprovalNotify) { "true" } else { "false" })
    "HYBRID_CLOUD_EGRESS_ENABLED"        = $(if ($EnableHybridCloud) { "true" } else { "false" })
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

foreach ($entry in $updates.GetEnumerator()) {
    Set-EnvKey -Lines $lines -Key $entry.Key -Value $entry.Value
}

$outDir = Split-Path -Parent $Output
if (-not [string]::IsNullOrWhiteSpace($outDir) -and (-not (Test-Path $outDir))) {
    New-Item -ItemType Directory -Force -Path $outDir | Out-Null
}
[System.IO.File]::WriteAllLines($Output, $lines, [System.Text.UTF8Encoding]::new($false))

Write-Host ""
Write-Host "[OK] 客户交付配置文件已生成: $Output" -ForegroundColor Green
Write-Host "  - 发行档位 : $Edition (版本锁定 0.9.0)"
Write-Host "  - 运行时白标: $BrandName / $KbName"
Write-Host "  - 混合云出域: $(if ($EnableHybridCloud) { '已解锁 (仅非敏感数据)' } else { '关闭 (纯私有本地模式)' })"
Write-Host "  - 企微空间同步: $(if ($EnableWecomWorkspace) { '开启' } else { '关闭' }) | 审批通知: $(if ($EnableApprovalNotify) { '开启' } else { '关闭' })"
Write-Host "  - 安全密钥 : 已自动生成高强度随机 DB/Redis/JWT/ASR/Sidecar 密钥"
Write-Host ""
Write-Host "下一步部署建议:" -ForegroundColor Yellow
Write-Host "  1. 启动全套服务: docker compose --profile asr --profile wecom-cli up -d"
Write-Host "  2. 绑定企微凭证: docker exec -it WeKnora-wecom-cli wecom-cli auth init"
Write-Host "  3. 上线前体检 : .\scripts\preflight_check.ps1"
