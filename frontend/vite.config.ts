import { fileURLToPath, URL } from 'node:url'
import { resolve, dirname } from 'node:path'
import { existsSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'
import { execSync } from 'node:child_process'
import { copyPdfJsWasm } from './scripts/copy-pdfjs-wasm.mjs'
import { createRequire } from 'node:module'
import { defineConfig, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import vueJsx from '@vitejs/plugin-vue-jsx'
import Components from 'unplugin-vue-components/vite'
import { TDesignResolver } from '@tdesign-vue-next/auto-import-resolver'
import JavaScriptObfuscator from 'javascript-obfuscator'

const __dirname = dirname(fileURLToPath(import.meta.url))
const require = createRequire(import.meta.url)

const pkg = require('./package.json') as { version?: string }
const FRONTEND_VERSION = pkg.version ?? 'unknown'

function resolveFrontendCommit(isProd: boolean): string {
  // 生产环境默认不向公网前端暴露真实 Git Commit ID
  if (isProd && process.env.VITE_EXPOSE_COMMIT !== 'true') {
    return 'release'
  }
  const fromEnv = process.env.VITE_FRONTEND_COMMIT || process.env.GITHUB_SHA
  if (fromEnv) {
    return fromEnv.slice(0, 7)
  }
  try {
    return execSync('git rev-parse --short HEAD', { stdio: ['ignore', 'pipe', 'ignore'] })
      .toString()
      .trim()
  } catch {
    return 'unknown'
  }
}

/**
 * 仅对自有业务 JS chunk 执行轻量混淆（跳过第三方 vendor 与超大依赖包）。
 * 必须在 generateBundle 阶段执行：renderChunk 阶段 Rollup 尚未把动态 import 的
 * `!~{...}~` 哈希占位符替换成最终文件名，若提前编码字符串会导致动态路由 chunk 404 白屏。
 */
function obfuscateAppChunks(enabled: boolean): Plugin {
  return {
    name: 'obfuscate-app-chunks',
    apply: 'build',
    enforce: 'post',
    generateBundle(_options, bundle) {
      if (!enabled) return
      for (const item of Object.values(bundle)) {
        if (item.type !== 'chunk') continue
        if (!item.fileName.endsWith('.js')) continue
        if (item.fileName.includes('vendor-')) continue
        const moduleIds = Object.keys(item.modules || {})
        const hasAppModule = moduleIds.some(
          (id) => !id.includes('node_modules') && !id.startsWith('\0'),
        )
        if (!hasAppModule || item.code.length > 600_000) continue
        const result = JavaScriptObfuscator.obfuscate(item.code, {
          compact: true,
          identifierNamesGenerator: 'hexadecimal',
          renameGlobals: false,
          stringArray: true,
          stringArrayEncoding: ['base64'],
          stringArrayThreshold: 0.75,
          splitStrings: true,
          splitStringsChunkLength: 10,
          // 保留相对 chunk 与静态资源路径，避免破坏 Vite 动态 import / CSS preload
          reservedStrings: ['^\\./', '^assets/', '!~\\{'],
          transformObjectKeys: false,
          controlFlowFlattening: false,
          deadCodeInjection: false,
          selfDefending: false,
          disableConsoleOutput: false,
          unicodeEscapeSequence: false,
        })
        item.code = result.getObfuscatedCode()
      }
    },
  }
}

/** Dev parity with nginx: serve embed.html for /embed/:channelId (not the main SPA). */
function embedHtmlDevFallback(): Plugin {
  return {
    name: 'embed-html-dev-fallback',
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        const raw = req.url ?? ''
        const qIdx = raw.indexOf('?')
        const path = qIdx >= 0 ? raw.slice(0, qIdx) : raw
        const qs = qIdx >= 0 ? raw.slice(qIdx) : ''
        if (path.startsWith('/embed/') && path !== '/embed.html' && !path.includes('.')) {
          req.url = `/embed.html${qs}`
        }
        next()
      })
    },
  }
}
const DEV_PROXY_TARGET =
  process.env.VITE_DEV_PROXY_TARGET ||
  process.env.FRONTEND_BACKEND_URL ||
  'http://localhost:8080'

function resolveVueOfficePptxEntry(): string {
  try {
    const pkgDir = dirname(require.resolve('@vue-office/pptx/package.json'))
    const candidates = [
      // Use ESM so setup hooks and render helpers share the application's Vue
      // runtime. The UMD entry's require('vue') can produce a second runtime in
      // Vite's dev optimizer, leaving template refs null and PPTX previews blank.
      resolve(pkgDir, 'lib/v3/vue-office-pptx.mjs'),
      resolve(pkgDir, 'lib/v3/index.js'),
      resolve(pkgDir, 'lib/index.js'),
    ]
    const matched = candidates.find((candidate) => existsSync(candidate))
    return matched ?? '@vue-office/pptx'
  } catch {
    return '@vue-office/pptx'
  }
}

function pdfJsWasmAssets(): Plugin {
  let wasmSource = ''
  let wasmOutput = ''
  return {
    name: 'pdfjs-wasm-assets',
    apply: 'build',
    configResolved(config) {
      const pdfjsBuild = require.resolve('pdfjs-dist/legacy/build/pdf.mjs')
      wasmSource = resolve(dirname(pdfjsBuild), '../../wasm')
      wasmOutput = resolve(config.root, config.build.outDir, 'pdfjs', 'wasm')
    },
    closeBundle() {
      copyPdfJsWasm(wasmSource, wasmOutput)
    },
  }
}

/** 构建期零依赖生成 .gz 伴生预压缩文件，配合 Nginx gzip_static on 零 CPU 下发。 */
function emitGzipAssets(): Plugin {
  let outDir = ''
  return {
    name: 'emit-gzip-assets',
    apply: 'build',
    configResolved(config) {
      outDir = resolve(config.root, config.build.outDir)
    },
    closeBundle() {
      const assetsDir = resolve(outDir, 'assets')
      if (!existsSync(assetsDir)) return
      for (const name of readdirSync(assetsDir)) {
        if (!/\.(?:js|css|svg)$/i.test(name)) continue
        const full = resolve(assetsDir, name)
        const st = statSync(full)
        if (!st.isFile() || st.size < 1024) continue
        const raw = readFileSync(full)
        const compressed = gzipSync(raw, { level: 9 })
        if (compressed.length < raw.length) {
          writeFileSync(`${full}.gz`, compressed)
        }
      }
    },
  }
}

export default defineConfig(({ mode }) => {
  const isProd = mode === 'production'
  const obfuscateEnabled = isProd && process.env.VITE_OBFUSCATE !== 'false'
  const frontendCommit = resolveFrontendCommit(isProd)

  return {
  base: process.env.VITE_BASE_PATH || '/',
  define: {
    __FRONTEND_VERSION__: JSON.stringify(FRONTEND_VERSION),
    __FRONTEND_COMMIT__: JSON.stringify(frontendCommit),
  },
  esbuild: isProd ? { drop: ['console', 'debugger'] } : undefined,
  build: {
    sourcemap: false,
    modulePreload: {
      resolveDependencies(_filename, deps, { hostId }) {
        // Embed iframe bootstraps with token exchange only; defer heavy chat chunks.
        if (hostId?.includes('embed')) {
          return deps.filter((dep) => !(
            dep.includes('vendor-mermaid')
            || dep.includes('vendor-highlight')
            || dep.includes('vendor-markdown')
            || dep.includes('vendor-tdesign')
            || dep.includes('botmsg')
            || dep.includes('usermsg')
            || dep.includes('EmbedBotMessage')
            || dep.includes('EmbedUserMessage')
            || dep.includes('AgentStreamDisplay')
            || dep.includes('EmbedChatCore')
            || dep.includes('fonts-')
          ))
        }
        // 主入口（尤其未登录首屏 /login）不预加载文档渲染与重型预览全家桶
        return deps.filter((dep) => !(
          dep.includes('vendor-mermaid')
          || dep.includes('vendor-highlight')
          || dep.includes('vendor-markdown')
          || dep.includes('docx-preview')
          || dep.includes('vue-office-pptx')
          || /(?:^|\/)(?:pdf|xlsx|rfb)-/.test(dep)
        ))
      },
    },
    rollupOptions: {
      input: {
        main: resolve(__dirname, 'index.html'),
        embed: resolve(__dirname, 'embed.html'),
      },
      output: {
        chunkFileNames(chunkInfo) {
          if (chunkInfo.name === 'index' && chunkInfo.facadeModuleId) {
            const normalized = chunkInfo.facadeModuleId.replace(/\\/g, '/')
            const viewMatch = normalized.match(/\/src\/views\/([^/]+)\/index\.vue$/)
            if (viewMatch) {
              return `assets/view-${viewMatch[1]}-[hash].js`
            }
            const dirMatch = normalized.match(/\/src\/([^/]+\/[^/]+)\/index\.(?:ts|js|vue)$/)
            if (dirMatch) {
              return `assets/${dirMatch[1].replace(/\//g, '-')}-[hash].js`
            }
          }
          if (chunkInfo.name === 'index' && Array.isArray(chunkInfo.moduleIds)) {
            const joined = chunkInfo.moduleIds.join('|').replace(/\\/g, '/')
            if (joined.includes('/src/views/chat/')) return 'assets/chunk-chat-[hash].js'
            if (joined.includes('/src/views/knowledge/')) return 'assets/chunk-knowledge-[hash].js'
            if (joined.includes('/src/views/settings/')) return 'assets/chunk-settings-[hash].js'
            return 'assets/chunk-shared-[hash].js'
          }
          return 'assets/[name]-[hash].js'
        },
        manualChunks(id) {
          const nid = id.replace(/\\/g, '/')
          if (nid.includes('commonjsHelpers')) return 'vendor-utils'
          if (!nid.includes('/node_modules/')) return
          if (
            nid.includes('/node_modules/vue/')
            || nid.includes('/node_modules/@vue/')
            || nid.includes('/node_modules/vue-router/')
            || nid.includes('/node_modules/pinia/')
            || nid.includes('/node_modules/vue-i18n/')
            || nid.includes('/node_modules/@intlify/')
          ) {
            return 'vendor-vue'
          }
          // 将公共基础工具独立拆包，避免 Rollup 将其并入 mermaid/highlight 大包导致登录页静态预加载。
          if (
            nid.includes('/node_modules/dayjs/')
            || nid.includes('/node_modules/lodash-es/')
            || nid.includes('/node_modules/lodash/')
            || nid.includes('/node_modules/axios/')
          ) {
            return 'vendor-utils'
          }
          if (
            nid.includes('/node_modules/mermaid/')
            || nid.includes('/node_modules/@mermaid-js/')
            || nid.includes('/node_modules/dagre')
            || nid.includes('/node_modules/cytoscape')
            || nid.includes('/node_modules/elkjs/')
            || nid.includes('/node_modules/d3-')
          ) {
            return 'vendor-mermaid'
          }
          if (
            nid.includes('/node_modules/marked/')
            || nid.includes('/node_modules/katex/')
          ) {
            return 'vendor-markdown'
          }
          if (nid.includes('/node_modules/highlight.js/')) {
            return 'vendor-highlight'
          }
          // 不再把整个 tdesign-vue-next 强行塞进单一 1.3MB 大包，
          // 由 unplugin-vue-components 按路由拆包，登录页仅加载用到的基础控件。
        },
      },
    },
  },
  plugins: [
    vue(),
    vueJsx(),
    Components({
      dts: false,
      resolvers: [
        TDesignResolver({
          library: 'vue-next',
          esm: true,
        }),
      ],
    }),
    embedHtmlDevFallback(),
    pdfJsWasmAssets(),
    obfuscateAppChunks(obfuscateEnabled),
    emitGzipAssets(),
  ],
  resolve: {
    dedupe: ['vue', 'vue-demi'],
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
      '@vue-office/pptx': resolveVueOfficePptxEntry(),
    },
  },
  server: {
    port: 5173,
    host: true,
    // 代理配置，用于开发环境
    proxy: {
      '/mcp/': {
        target: DEV_PROXY_TARGET,
        changeOrigin: true,
        secure: false,
        // Streamable HTTP may keep an SSE response open for long-running tools.
        timeout: 3_600_000,
        proxyTimeout: 3_600_000,
      },
      '/api': {
        target: DEV_PROXY_TARGET,
        changeOrigin: true,
        secure: false,
        // 沙箱终端等 WebSocket 升级请求也走 /api，必须开启 WS 转发，
        // 否则浏览器侧握手失败、前端表现为"一直正在连接"。
        ws: true,
        // Cube fork snapshots pause a live MicroVM; 30s axios/proxy defaults
        // abort the POST and the backend then 500s on a canceled persist.
        timeout: 180_000,
        proxyTimeout: 180_000,
      },
      '/files': {
        target: DEV_PROXY_TARGET,
        changeOrigin: true,
        secure: false,
      }
    }
  },
  // `vite preview` 用生产构建产物(dist)本地起服务，是最接近 release 镜像的环境：
  // 同样的压缩 / 拆包 / CSS 加载顺序，可提前暴露只在生产构建出现的问题
  // （如主题变量被打包顺序覆盖）。用法：npm run build && npm run preview
  preview: {
    port: 4173,
    host: true,
    proxy: {
      '/mcp/': {
        target: DEV_PROXY_TARGET,
        changeOrigin: true,
        secure: false,
        timeout: 3_600_000,
        proxyTimeout: 3_600_000,
      },
      '/api': {
        target: DEV_PROXY_TARGET,
        changeOrigin: true,
        secure: false,
        ws: true,
        timeout: 180_000,
        proxyTimeout: 180_000,
      },
      '/files': {
        target: DEV_PROXY_TARGET,
        changeOrigin: true,
        secure: false,
      }
    }
  }
  }
})
