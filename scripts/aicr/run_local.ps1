<#
.SYNOPSIS
    InfoHub 本机一键多 Agent AICR 预审脚本。

.EXAMPLE
    .\scripts\aicr\run_local.ps1              # 对比 origin/master...HEAD
    .\scripts\aicr\run_local.ps1 -Staged      # 仅扫描 git add 暂存区
    .\scripts\aicr\run_local.ps1 -Base HEAD~1 # 对比最近一次提交
#>
[CmdletBinding()]
param(
    [string]$Base = 'origin/master',
    [switch]$Staged,
    [switch]$NoLLM,
    [switch]$FailOnP0
)

$ErrorActionPreference = 'Stop'
$RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
Set-Location $RepoRoot

$reportPath = Join-Path $env:TEMP 'infohub-aicr-report.md'
$pyArgs = @('scripts/aicr/run_aicr.py', '--output-md', $reportPath)
if ($Staged) {
    $pyArgs += '--staged'
} else {
    $pyArgs += @('--base', $Base)
}
if ($NoLLM) { $pyArgs += '--no-llm' }
if ($FailOnP0) { $pyArgs += '--fail-on-p0' }

Write-Host '==> 启动 InfoHub 多 Agent AICR 预审...' -ForegroundColor Cyan
& python @pyArgs
$code = $LASTEXITCODE
Write-Host ""
Get-Content $reportPath -Encoding UTF8
Write-Host "完整报告已保存至：${reportPath}" -ForegroundColor DarkGray
exit $code
