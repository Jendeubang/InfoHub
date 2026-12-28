<#
.SYNOPSIS
    一键免密发布 企业知识中台 (InfoHub / WeKnora) 到腾讯云服务器（零 Docker 镜像层膨胀）。

.DESCRIPTION
    通过 /opt/infohub/docker-compose.override.yml 热挂载：
      - 后端二进制：./WeKnora -> /app/WeKnora:ro
      - 前端静态包：./frontend-dist -> /usr/share/nginx/html
    云端彻底告别 docker build，既不会叠加 273 MB 僵尸镜像层，也能实现 8~20 秒极速发布。

.EXAMPLE
    .\scripts\deploy-cloud.ps1                  # 编译并同步前后端（全量）
    .\scripts\deploy-cloud.ps1 -FrontendOnly    # 仅构建并同步前端（~14 MB，8 秒完成）
    .\scripts\deploy-cloud.ps1 -BackendOnly     # 仅编译并同步后端（零镜像层，~20 秒完成）
    .\scripts\deploy-cloud.ps1 -SkipBuild       # 跳过本机编译，直接同步当前产物
    .\scripts\deploy-cloud.ps1 -RunSqlSync      # 发布同时执行幂等 SQL 补齐（成员/企微姓名/8位密码策略）
#>
[CmdletBinding()]
param(
    [string]$HostAddr = 'root@139.199.174.69',
    [string]$RemoteDir = '/opt/infohub',
    [switch]$BackendOnly,
    [switch]$FrontendOnly,
    [switch]$SkipBuild,
    [switch]$RunSqlSync
)

$ErrorActionPreference = 'Stop'
$RepoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $RepoRoot

if ($BackendOnly -and $FrontendOnly) {
    throw '不能同时指定 -BackendOnly 和 -FrontendOnly'
}

$doBackend = -not $FrontendOnly
$doFrontend = -not $BackendOnly
$sshKey = Join-Path $HOME '.ssh\id_ed25519'
$sshOpts = @('-4', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=10', '-o', 'ServerAliveInterval=15', '-o', 'ServerAliveCountMax=3', '-o', 'IdentitiesOnly=yes', '-o', 'StrictHostKeyChecking=accept-new')
if (Test-Path $sshKey) { $sshOpts += @('-i', $sshKey) }

Write-Host '==> [1/5] 检查腾讯云免密 SSH 连通性...' -ForegroundColor Cyan
$pingOut = & ssh @sshOpts $HostAddr 'echo SSH_OK' 2>&1
if ($LASTEXITCODE -ne 0 -or ($pingOut -notmatch 'SSH_OK')) {
    Write-Host ''
    Write-Host '免密 SSH 尚未配置完成，请先在本机 PowerShell 执行以下一次性授权命令（输入一次腾讯云 root 密码）：' -ForegroundColor Yellow
    Write-Host "  type `"$HOME\.ssh\id_ed25519.pub`" | ssh $HostAddr `"mkdir -p ~/.ssh && chmod 700 ~/.ssh && cat >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys`"" -ForegroundColor Green
    exit 1
}
Write-Host "    已免密连接 $HostAddr" -ForegroundColor Green

$tmpDir = Join-Path $env:TEMP 'infohub-deploy'
if (Test-Path $tmpDir) { Remove-Item -Recurse -Force $tmpDir }
New-Item -ItemType Directory -Path $tmpDir | Out-Null

try {
    # 1. 构建阶段
    $binPath = Join-Path $tmpDir 'WeKnora'
    if ($doBackend) {
        if ($SkipBuild -and (Test-Path (Join-Path $RepoRoot 'tmp_build\WeKnora'))) {
            Copy-Item (Join-Path $RepoRoot 'tmp_build\WeKnora') $binPath
            Write-Host '==> [2/5] 复用已有后端二进制 tmp_build/WeKnora' -ForegroundColor Cyan
        } else {
            $builderImage = 'weknora-go-builder:1.26'
            $existingBuilder = (& docker images -q $builderImage | Out-String).Trim()
            if (-not $existingBuilder) {
                Write-Host "    首次准备带 libsqlite3-dev 的本地 Go 编译镜像 (${builderImage})..." -ForegroundColor Cyan
                $builderDf = @"
FROM golang:1.26-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends libsqlite3-dev && rm -rf /var/lib/apt/lists/*
"@
                $builderDf | docker build -t $builderImage -
                if ($LASTEXITCODE -ne 0) { throw '准备 Go 编译镜像失败' }
            }
            Write-Host '==> [2/5] Docker 编译精简 Linux 后端二进制 (-s -w)...' -ForegroundColor Cyan
            docker run --rm `
                -v "${RepoRoot}:/src" `
                -v "${tmpDir}:/out" `
                -v weknora-go-mod-cache:/go/pkg/mod `
                -v weknora-go-build-cache:/root/.cache/go-build `
                -w /src `
                -e GOPROXY=https://goproxy.cn,direct `
                -e CGO_ENABLED=1 `
                $builderImage `
                go build '-ldflags=-s -w' -o /out/WeKnora ./cmd/server
            if ($LASTEXITCODE -ne 0) { throw '后端编译失败' }
        }
        $binMB = [math]::Round((Get-Item $binPath).Length / 1MB, 1)
        Write-Host "    后端二进制就绪 (${binMB} MB)" -ForegroundColor Green
    } else {
        Write-Host '==> [2/5] 跳过后端编译 (-FrontendOnly)' -ForegroundColor DarkGray
    }

    if ($doFrontend) {
        if (-not $SkipBuild) {
            Write-Host '==> [3/5] 构建前端生产包 (vite build)...' -ForegroundColor Cyan
            Push-Location (Join-Path $RepoRoot 'frontend')
            try {
                npm run build
                if ($LASTEXITCODE -ne 0) { throw '前端构建失败' }
            } finally {
                Pop-Location
            }
        } else {
            Write-Host '==> [3/5] 跳过前端构建，直接同步 frontend/dist (-SkipBuild)' -ForegroundColor Cyan
        }
        if (-not (Test-Path (Join-Path $RepoRoot 'frontend\dist\index.html'))) {
            throw '未找到 frontend/dist/index.html，请先构建前端'
        }
    } else {
        Write-Host '==> [3/5] 跳过前端构建 (-BackendOnly)' -ForegroundColor DarkGray
    }

    # 2. 打包轻量传输包并免密上传
    Write-Host '==> [4/5] 压缩并上传变更产物至腾讯云...' -ForegroundColor Cyan
    $remoteTar = '/tmp/infohub-sync.tar.gz'
    $localTar = Join-Path $tmpDir 'infohub-sync.tar.gz'

    $stage = Join-Path $tmpDir 'stage'
    New-Item -ItemType Directory -Path $stage | Out-Null
    $packItems = @()
    if ($doBackend) {
        Copy-Item $binPath (Join-Path $stage 'WeKnora')
        $packItems += 'WeKnora'
    }
    if ($doFrontend) {
        Copy-Item -Recurse (Join-Path $RepoRoot 'frontend\dist') (Join-Path $stage 'dist')
        $packItems += 'dist'
        # 同步容器 Nginx 配置与入口脚本（透传 X-Forwarded-Proto、gzip_static、20M 技能上限与 zh-CN 默认）
        $nginxStage = Join-Path $stage 'frontend-nginx'
        New-Item -ItemType Directory -Path $nginxStage | Out-Null
        foreach ($nf in @('nginx.conf', 'nginx-http.conf', 'nginx-api-proxy.conf', 'docker-entrypoint.sh')) {
            Copy-Item (Join-Path $RepoRoot "frontend\$nf") (Join-Path $nginxStage $nf)
        }
        $packItems += 'frontend-nginx'
    }

    & tar.exe -czf $localTar -C $stage @packItems
    if ($LASTEXITCODE -ne 0) { throw '压缩产物失败' }
    $tarMB = [math]::Round((Get-Item $localTar).Length / 1MB, 2)
    Write-Host "    待传输体积：${tarMB} MB" -ForegroundColor Green

    & scp @sshOpts $localTar "${HostAddr}:${remoteTar}"
    if ($LASTEXITCODE -ne 0) { throw 'SCP 上传失败' }

    # 3. 远端热切换与自检（零 docker build、零新镜像层）
    Write-Host '==> [5/5] 云端零膨胀热切换并健康自检...' -ForegroundColor Cyan
    $doBackendFlag = if ($doBackend) { '1' } else { '0' }
    $doFrontendFlag = if ($doFrontend) { '1' } else { '0' }
    $doSqlFlag = if ($RunSqlSync) { '1' } else { '0' }

    $remoteScript = @"
set -euo pipefail
APP_DIR="$RemoteDir"
WORK="/tmp/infohub-sync-unpack"
rm -rf "`$WORK" && mkdir -p "`$WORK"
tar -xzf "$remoteTar" -C "`$WORK"
rm -f "$remoteTar"

NEED_RECREATE=""
HAS_BAK_BACKEND=""
HAS_BAK_FRONTEND_DIST=""
HAS_BAK_FRONTEND_NGINX=""

rollback_deploy() {
  echo "[WARN] 检测到发布自检失败，开始自动回滚至上一可用版本..."
  if [ "$doBackendFlag" = "1" ] && [ "`$HAS_BAK_BACKEND" = "1" ] && [ -f "`$APP_DIR/WeKnora.bak" ]; then
    docker stop WeKnora-app >/dev/null 2>&1 || true
    mv -f "`$APP_DIR/WeKnora.bak" "`$APP_DIR/WeKnora"
    docker start WeKnora-app >/dev/null 2>&1 || true
  fi
  if [ "$doFrontendFlag" = "1" ]; then
    if [ "`$HAS_BAK_FRONTEND_DIST" = "1" ] && [ -d "`$APP_DIR/frontend-dist.bak" ]; then
      rm -rf "`$APP_DIR/frontend-dist"
      mv "`$APP_DIR/frontend-dist.bak" "`$APP_DIR/frontend-dist"
    fi
    if [ "`$HAS_BAK_FRONTEND_NGINX" = "1" ] && [ -d "`$APP_DIR/frontend-nginx.bak" ]; then
      rm -rf "`$APP_DIR/frontend-nginx"
      mv "`$APP_DIR/frontend-nginx.bak" "`$APP_DIR/frontend-nginx"
    fi
    docker restart WeKnora-frontend >/dev/null 2>&1 || true
  fi
  for r_i in `$(seq 1 10); do
    if curl -fsS --max-time 3 http://127.0.0.1:8080/health >/dev/null 2>&1; then
      echo "[ROLLBACK_DONE] 旧版本后端健康检查已恢复"
      break
    fi
    sleep 3
  done
  rm -rf "`$WORK" "`$APP_DIR/WeKnora.bak" "`$APP_DIR/frontend-dist.bak" "`$APP_DIR/frontend-nginx.bak"
}

if [ "$doBackendFlag" = "1" ]; then
  if [ -f "`$APP_DIR/WeKnora" ]; then
    cp -a "`$APP_DIR/WeKnora" "`$APP_DIR/WeKnora.bak"
    HAS_BAK_BACKEND="1"
  fi
  cp -f "`$WORK/WeKnora" "`$APP_DIR/WeKnora.new"
  chmod 755 "`$APP_DIR/WeKnora.new"
  if docker ps --format '{{.Names}}' | grep -qx 'WeKnora-app'; then
    docker stop WeKnora-app >/dev/null
  fi
  mv -f "`$APP_DIR/WeKnora.new" "`$APP_DIR/WeKnora"
fi

if [ "$doFrontendFlag" = "1" ]; then
  if [ -d "`$APP_DIR/frontend-dist" ]; then
    rm -rf "`$APP_DIR/frontend-dist.bak"
    cp -a "`$APP_DIR/frontend-dist" "`$APP_DIR/frontend-dist.bak"
    HAS_BAK_FRONTEND_DIST="1"
  fi
  mkdir -p "`$APP_DIR/frontend-dist"
  find "`$APP_DIR/frontend-dist" -mindepth 1 -delete
  cp -a "`$WORK/dist/." "`$APP_DIR/frontend-dist/"
  chmod -R a+rX "`$APP_DIR/frontend-dist"
  if [ -d "`$WORK/frontend-nginx" ]; then
    if [ -d "`$APP_DIR/frontend-nginx" ]; then
      rm -rf "`$APP_DIR/frontend-nginx.bak"
      cp -a "`$APP_DIR/frontend-nginx" "`$APP_DIR/frontend-nginx.bak"
      HAS_BAK_FRONTEND_NGINX="1"
    fi
    mkdir -p "`$APP_DIR/frontend-nginx"
    cp -f "`$WORK/frontend-nginx/"* "`$APP_DIR/frontend-nginx/"
    chmod 644 "`$APP_DIR/frontend-nginx/"*.conf
    chmod 755 "`$APP_DIR/frontend-nginx/docker-entrypoint.sh"
  fi
fi

# 首次迁移/增量补齐挂载：严禁覆盖已有 wecom-cli 与 docreader 自定义挂载
OVERRIDE="`$APP_DIR/docker-compose.override.yml"
if [ -d "`$APP_DIR/frontend-nginx" ] && [ -f "`$OVERRIDE" ]; then
  if ! grep -q 'frontend-nginx/nginx-api-proxy.conf' "`$OVERRIDE" 2>/dev/null; then
    python3 - "`$OVERRIDE" <<'PY'
import sys
path = sys.argv[1]
with open(path, 'r', encoding='utf-8') as f:
    content = f.read()
marker = '      - ./frontend-dist:/usr/share/nginx/html\n'
extra = (
    '      - ./frontend-nginx/nginx.conf:/etc/nginx/templates/default.conf.template:ro\n'
    '      - ./frontend-nginx/nginx-http.conf:/etc/nginx/templates/00-weknora-http.conf.template:ro\n'
    '      - ./frontend-nginx/nginx-api-proxy.conf:/etc/nginx/api-proxy.conf:ro\n'
    '      - ./frontend-nginx/docker-entrypoint.sh:/docker-entrypoint.sh:ro\n'
)
if marker in content and 'frontend-nginx/nginx-api-proxy.conf' not in content:
    content = content.replace(marker, marker + extra, 1)
    with open(path, 'w', encoding='utf-8') as f:
        f.write(content)
    print('PATCHED_OVERRIDE_FRONTEND_NGINX')
PY
    NEED_RECREATE="1"
  fi
fi
if [ -d "`$APP_DIR/frontend-dist" ] && [ -f "`$APP_DIR/WeKnora" ]; then
  if ! grep -q 'frontend-dist:/usr/share/nginx/html' "`$OVERRIDE" 2>/dev/null; then
    cat > "`$OVERRIDE" <<'YAML'
services:
  app:
    volumes:
      - ./WeKnora:/app/WeKnora:ro
  frontend:
    volumes:
      - ./frontend-dist:/usr/share/nginx/html
YAML
    NEED_RECREATE="1"
  fi
elif [ -f "`$APP_DIR/WeKnora" ]; then
  if [ ! -f "`$OVERRIDE" ]; then
    cat > "`$OVERRIDE" <<'YAML'
services:
  app:
    volumes:
      - ./WeKnora:/app/WeKnora:ro
YAML
    NEED_RECREATE="1"
  fi
fi

if [ "$doSqlFlag" = "1" ] && docker ps --format '{{.Names}}' | grep -qx 'WeKnora-postgres'; then
  docker exec -i WeKnora-postgres sh -c 'psql -U "`${POSTGRES_USER:-postgres}" -d "`${POSTGRES_DB:-weknora}"' <<'SQL'
INSERT INTO system_settings (key, value, value_type, category, last_modified_by, updated_at)
VALUES ('auth.complex_password_enabled', 'false'::jsonb, 'bool', 'auth', 'system', NOW())
ON CONFLICT (key) DO UPDATE
SET value = 'false'::jsonb, value_type = 'bool', category = 'auth', last_modified_by = 'system', updated_at = NOW();

INSERT INTO tenant_members (tenant_id, user_id, role, status, joined_at, created_at, updated_at)
SELECT u.tenant_id, u.id, 'viewer', 'active', NOW(), NOW(), NOW()
FROM users u
WHERE u.is_active = true AND u.tenant_id > 0
  AND NOT EXISTS (
    SELECT 1 FROM tenant_members tm
    WHERE tm.tenant_id = u.tenant_id AND tm.user_id = u.id AND tm.deleted_at IS NULL
  );

UPDATE users u
SET username = w.name, updated_at = NOW()
FROM wecom_user w
WHERE w.local_user_id = u.id
  AND w.deleted_at IS NULL
  AND COALESCE(TRIM(w.name), '') <> ''
  AND u.username LIKE 'wecom_%'
  AND NOT EXISTS (
    SELECT 1 FROM users u2
    WHERE u2.username = w.name AND u2.id <> u.id AND u2.deleted_at IS NULL
  );
SQL
fi

cd "`$APP_DIR"
if [ "`$NEED_RECREATE" = "1" ]; then
  if [ "$doBackendFlag" = "1" ]; then
    docker compose --profile asr --profile wecom-cli up -d --force-recreate app frontend
  else
    docker compose --profile asr --profile wecom-cli up -d --force-recreate frontend
  fi
else
  if [ "$doBackendFlag" = "1" ]; then docker start WeKnora-app >/dev/null; fi
  if [ "$doFrontendFlag" = "1" ]; then docker restart WeKnora-frontend >/dev/null; fi
fi

rm -rf "`$WORK"
echo "[INFO] 等待 InfoHub 健康检查..."
APP_HEALTH=""
for i in `$(seq 1 15); do
  if curl -fsS --max-time 3 http://127.0.0.1:8080/health >/dev/null 2>&1; then
    APP_HEALTH="`$(curl -fsS http://127.0.0.1:8080/health)"
    break
  fi
  if [ "`$i" -eq 15 ]; then
    echo "[ERR] 健康检查超时，最近 40 行后端日志："
    docker logs --tail 40 WeKnora-app || true
    rollback_deploy
    exit 1
  fi
  sleep 3
done
HTTPS_8443="`$(curl -ks -o /dev/null -w '%{http_code}' https://127.0.0.1:8443/ || true)"
echo "APP_HEALTH=`$APP_HEALTH"
echo "HTTPS_8443=`$HTTPS_8443"
df -h / | tail -n 1
if [ "`$HTTPS_8443" != "200" ]; then
  echo "[ERR] HTTPS 8443 返回异常: `$HTTPS_8443，最近 40 行前端日志："
  docker logs --tail 40 WeKnora-frontend || true
  rollback_deploy
  exit 1
fi
rm -rf "`$APP_DIR/WeKnora.bak" "`$APP_DIR/frontend-dist.bak" "`$APP_DIR/frontend-nginx.bak"
echo "CLOUD_DEPLOY_SUCCESS"
"@ -replace "`r`n", "`n"

    $remoteB64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($remoteScript))
    & ssh @sshOpts $HostAddr "echo $remoteB64 | base64 -d | bash -s"
    if ($LASTEXITCODE -ne 0) { throw '远端热切换执行失败' }
    Write-Host '==> 发布完成！云端零镜像层膨胀且自检通过。' -ForegroundColor Green
} finally {
    if (Test-Path $tmpDir) { Remove-Item -Recurse -Force $tmpDir }
}
