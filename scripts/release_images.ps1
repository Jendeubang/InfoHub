<#
.SYNOPSIS
    InfoHub 企业知识中台 —— 镜像构建、腾讯云 TCR 推送与离线导出脚本 (Windows PowerShell 5.1+)
.DESCRIPTION
    解决自定义镜像与上游 WeKnora 镜像混用问题，支持三种交付流：
      1) build    : 在本机构建并打标 4 个自研镜像 (infohub-ui / infohub-app / infohub-asr / infohub-wecom-cli)
      2) push-tcr : 推送镜像到腾讯云容器镜像服务 TCR（个人版免费，例如 ccr.ccs.tencentyun.com/xiaozhifeng）
      3) export   : 导出离线 .tar.gz 镜像包 + SHA256 校验文件，供 scp 上传到腾讯云后 docker load 导入
      4) load     : 校验并导入离线镜像包
.EXAMPLE
    # 1. 构建当前版本 (读取 VERSION 文件) 的 4 个自研镜像
    .\scripts\release_images.ps1 -Action build

    # 2. 登录并推送到腾讯云 TCR（先执行 docker login ccr.ccs.tencentyun.com）
    .\scripts\release_images.ps1 -Action push-tcr -RegistryPrefix ccr.ccs.tencentyun.com/xiaozhifeng

    # 3. 推送到 TCR 时顺带镜像基础组件 (docreader / postgres / redis / caddy)
    .\scripts\release_images.ps1 -Action push-tcr -RegistryPrefix ccr.ccs.tencentyun.com/xiaozhifeng -IncludeBase

    # 4. 导出离线镜像包（不含基础镜像，体积小，适合服务器能拉 DockerHub/镜像源的场景）
    .\scripts\release_images.ps1 -Action export

    # 5. 导出全量离线镜像包（含 docreader/postgres/redis/caddy，适合服务器完全隔离场景）
    .\scripts\release_images.ps1 -Action export -IncludeBase
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet("build", "push-tcr", "export", "load")]
    [string]$Action,

    [string]$Version = "",
    [string]$LocalPrefix = "infohub",
    [string]$RegistryPrefix = "",
    [string]$OutputDir = "",
    [string]$ArchivePath = "",
    [switch]$IncludeBase,
    [switch]$WithAnydoc,
    [switch]$SkipBuild
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $RepoRoot

try {
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $verFile = Join-Path $RepoRoot "VERSION"
        if (Test-Path $verFile) {
            $Version = (Get-Content $verFile -Raw).Trim()
        } else {
            $Version = "0.1.4"
        }
    }
    if ([string]::IsNullOrWhiteSpace($OutputDir)) {
        $OutputDir = Join-Path $RepoRoot "dist-images"
    }

    $CommitId = (git rev-parse --short HEAD 2>$null)
    if ([string]::IsNullOrWhiteSpace($CommitId)) { $CommitId = "unknown" }
    $BuildTime = (Get-Date).ToString("yyyy-MM-ddTHH:mm:ssK")

    $CustomImages = @(
        @{ Service = "frontend";  Repo = "infohub-ui" },
        @{ Service = "app";       Repo = "infohub-app" },
        @{ Service = "asr";       Repo = "infohub-asr" },
        @{ Service = "wecom-cli"; Repo = "infohub-wecom-cli" }
    )

    $BaseImages = @(
        @{ Source = "wechatopenai/weknora-docreader:0.9.0"; MirrorRepo = "infohub-docreader"; Tag = "0.9.0" },
        @{ Source = "paradedb/paradedb:v0.25.11-pg17";      MirrorRepo = "paradedb";          Tag = "v0.25.11-pg17" },
        @{ Source = "redis:7.0-alpine";                     MirrorRepo = "redis";             Tag = "7.0-alpine" },
        @{ Source = "caddy:2.8-alpine";                     MirrorRepo = "caddy";             Tag = "2.8-alpine" }
    )

    function Invoke-BuildCustomImages {
        Write-Host "======================================================================" -ForegroundColor Cyan
        Write-Host "  InfoHub 构建自研镜像: ${LocalPrefix}/infohub-*:${Version} (commit=${CommitId})" -ForegroundColor Cyan
        Write-Host "======================================================================" -ForegroundColor Cyan

        $env:INFOHUB_IMAGE_PREFIX = $LocalPrefix
        $env:INFOHUB_VERSION = $Version
        $env:VERSION_ARG = $Version
        $env:COMMIT_ID_ARG = $CommitId
        $env:VITE_FRONTEND_COMMIT = $CommitId
        $env:BUILD_TIME_ARG = $BuildTime
        $env:WITH_ANYDOC = if ($WithAnydoc) { "1" } else { "0" }

        docker compose --profile asr --profile wecom-cli build frontend app asr wecom-cli
        if ($LASTEXITCODE -ne 0) {
            throw "docker compose build 失败 (exit=$LASTEXITCODE)"
        }

        Write-Host "[OK] 自研镜像构建完成：" -ForegroundColor Green
        foreach ($img in $CustomImages) {
            $full = "${LocalPrefix}/$($img.Repo):${Version}"
            $size = docker image inspect $full --format "{{.Size}}" 2>$null
            $mb = if ($size) { [math]::Round([double]$size / 1MB, 1) } else { 0 }
            Write-Host "  - $full (${mb} MB)"
        }
    }

    function Ensure-ImagePresent([string]$ImageRef) {
        docker image inspect $ImageRef 2>$null | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Host "[INFO] 本地缺少镜像 $ImageRef，尝试拉取..." -ForegroundColor Yellow
            docker pull $ImageRef
            if ($LASTEXITCODE -ne 0) {
                throw "无法获取镜像 $ImageRef，请先执行 build 或检查网络"
            }
        }
    }

    switch ($Action) {
        "build" {
            Invoke-BuildCustomImages
        }

        "push-tcr" {
            if ([string]::IsNullOrWhiteSpace($RegistryPrefix)) {
                throw "push-tcr 必须提供 -RegistryPrefix，例如: ccr.ccs.tencentyun.com/xiaozhifeng"
            }
            $RegClean = $RegistryPrefix.TrimEnd("/")
            if (-not $SkipBuild) {
                Invoke-BuildCustomImages
            }

            Write-Host ""
            Write-Host "======================================================================" -ForegroundColor Cyan
            Write-Host "  推送镜像到 TCR: ${RegClean}" -ForegroundColor Cyan
            Write-Host "======================================================================" -ForegroundColor Cyan

            foreach ($img in $CustomImages) {
                $src = "${LocalPrefix}/$($img.Repo):${Version}"
                $dst = "${RegClean}/$($img.Repo):${Version}"
                Ensure-ImagePresent $src
                Write-Host "[TAG & PUSH] $src -> $dst"
                docker tag $src $dst
                if ($LASTEXITCODE -ne 0) { throw "docker tag 失败: $dst" }
                docker push $dst
                if ($LASTEXITCODE -ne 0) { throw "docker push 失败: $dst（请先运行 docker login $($RegClean.Split('/')[0])）" }
            }

            if ($IncludeBase) {
                foreach ($b in $BaseImages) {
                    Ensure-ImagePresent $b.Source
                    $dst = "${RegClean}/$($b.MirrorRepo):$($b.Tag)"
                    Write-Host "[TAG & PUSH BASE] $($b.Source) -> $dst"
                    docker tag $b.Source $dst
                    docker push $dst
                    if ($LASTEXITCODE -ne 0) { throw "docker push 基础镜像失败: $dst" }
                }
            }

            Write-Host ""
            Write-Host "[OK] 推送完成！在腾讯云服务器的 .env 中配置以下两行即可直接拉取启动：" -ForegroundColor Green
            Write-Host "  INFOHUB_IMAGE_PREFIX=${RegClean}"
            Write-Host "  INFOHUB_VERSION=${Version}"
            if ($IncludeBase) {
                Write-Host "  DOCREADER_IMAGE=${RegClean}/infohub-docreader:0.9.0"
            }
            Write-Host ""
            Write-Host "服务器执行命令：" -ForegroundColor Cyan
            Write-Host "  docker login $($RegClean.Split('/')[0])"
            Write-Host "  docker compose -f docker-compose.yml -f docker-compose.https.yml --profile asr --profile wecom-cli pull"
            Write-Host "  docker compose -f docker-compose.yml -f docker-compose.https.yml --profile asr --profile wecom-cli up -d"
        }

        "export" {
            if (-not $SkipBuild) {
                Invoke-BuildCustomImages
            }
            if (-not (Test-Path $OutputDir)) {
                New-Item -ItemType Directory -Path $OutputDir -Force | Out-Null
            }

            $imagesToSave = @()
            foreach ($img in $CustomImages) {
                $ref = "${LocalPrefix}/$($img.Repo):${Version}"
                Ensure-ImagePresent $ref
                $imagesToSave += $ref
            }
            if ($IncludeBase) {
                foreach ($b in $BaseImages) {
                    Ensure-ImagePresent $b.Source
                    $imagesToSave += $b.Source
                }
            }

            $suffix = if ($IncludeBase) { "full" } else { "custom" }
            $tarPath = Join-Path $OutputDir "infohub-${Version}-${suffix}-images.tar"
            $gzPath = "${tarPath}.gz"

            Write-Host "======================================================================" -ForegroundColor Cyan
            Write-Host "  导出离线镜像包 ($($imagesToSave.Count) 个镜像) -> $gzPath" -ForegroundColor Cyan
            Write-Host "======================================================================" -ForegroundColor Cyan
            foreach ($ref in $imagesToSave) { Write-Host "  + $ref" }

            if (Test-Path $tarPath) { Remove-Item $tarPath -Force }
            if (Test-Path $gzPath)  { Remove-Item $gzPath -Force }

            & docker save -o $tarPath @imagesToSave
            if ($LASTEXITCODE -ne 0) { throw "docker save 失败 (exit=$LASTEXITCODE)" }

            # 优先使用 gzip（Git Bash/系统），否则用 .NET GZipStream 压缩
            $gzipCmd = Get-Command gzip -ErrorAction SilentlyContinue
            if ($gzipCmd) {
                & gzip -f $tarPath
                if ($LASTEXITCODE -ne 0) { throw "gzip 压缩失败" }
            } else {
                $inStream = [System.IO.File]::OpenRead($tarPath)
                $outStream = [System.IO.File]::Create($gzPath)
                $gzStream = New-Object System.IO.Compression.GZipStream($outStream, [System.IO.Compression.CompressionLevel]::Optimal)
                try {
                    $inStream.CopyTo($gzStream)
                } finally {
                    $gzStream.Dispose()
                    $outStream.Dispose()
                    $inStream.Dispose()
                }
                Remove-Item $tarPath -Force
            }

            $hash = (Get-FileHash -Path $gzPath -Algorithm SHA256).Hash.ToLowerInvariant()
            $fileName = Split-Path -Leaf $gzPath
            $shaFile = Join-Path $OutputDir "SHA256SUMS.txt"
            "${hash}  ${fileName}" | Set-Content -Path $shaFile -Encoding UTF8

            $sizeMB = [math]::Round((Get-Item $gzPath).Length / 1MB, 1)
            Write-Host ""
            Write-Host "[OK] 离线镜像包已导出: $gzPath (${sizeMB} MB)" -ForegroundColor Green
            Write-Host "[OK] 校验清单已生成  : $shaFile" -ForegroundColor Green
            Write-Host ""
            Write-Host "上传到腾讯云服务器后导入命令：" -ForegroundColor Cyan
            Write-Host "  scp $gzPath $shaFile root@<服务器IP>:/opt/infohub/dist-images/"
            Write-Host "  ssh root@<服务器IP> 'cd /opt/infohub && ./scripts/release_images.sh load --archive dist-images/${fileName}'"
        }

        "load" {
            if ([string]::IsNullOrWhiteSpace($ArchivePath) -or -not (Test-Path $ArchivePath)) {
                throw "请通过 -ArchivePath 指定存在的 .tar 或 .tar.gz 离线镜像包"
            }
            Write-Host "[INFO] 正在导入镜像包: $ArchivePath ..."
            docker load -i $ArchivePath
            if ($LASTEXITCODE -ne 0) { throw "docker load 失败" }
            Write-Host "[OK] 离线镜像导入完成！" -ForegroundColor Green
        }
    }
}
finally {
    Pop-Location
}
