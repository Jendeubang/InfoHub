import { MessagePlugin } from "tdesign-vue-next";
import i18n from '@/i18n';
import { shouldRejectKnowledgeFileType } from "./fileTypeVerification";

// 声明全局运行时配置类型
declare global {
  interface Window {
    __RUNTIME_CONFIG__?: {
      MAX_FILE_SIZE_MB?: number;
      MAX_SKILL_BUNDLE_SIZE_MB?: number;
      DEFAULT_LOCALE?: string;
      AUTO_GUIDE_ENABLED?: boolean;
    };
  }
}

function positiveMegabytes(value: unknown, fallback: number): number {
  const n = typeof value === 'number' ? value : Number(value)
  return Number.isFinite(n) && n > 0 ? n : fallback
}

// 从运行时配置获取最大文件大小(MB)，支持 Docker 环境动态配置
// 优先级：运行时配置 > 构建时环境变量 > 默认值 50MB
export const MAX_FILE_SIZE_MB = positiveMegabytes(
  window.__RUNTIME_CONFIG__?.MAX_FILE_SIZE_MB ?? import.meta.env.VITE_MAX_FILE_SIZE_MB,
  50,
)
export const MAX_FILE_SIZE_BYTES = MAX_FILE_SIZE_MB * 1024 * 1024

// Skill zips are larger than knowledge files (GitHub zipballs, ppt-master).
// Never below the knowledge cap; ceiling matches the Go uncompressed archive cap.
export const MAX_SKILL_BUNDLE_SIZE_MB = Math.min(
  512,
  Math.max(
    positiveMegabytes(
      window.__RUNTIME_CONFIG__?.MAX_SKILL_BUNDLE_SIZE_MB
        ?? import.meta.env.VITE_MAX_SKILL_BUNDLE_SIZE_MB,
      256,
    ),
    MAX_FILE_SIZE_MB,
  ),
)
export const MAX_SKILL_BUNDLE_SIZE_BYTES = MAX_SKILL_BUNDLE_SIZE_MB * 1024 * 1024

export function generateRandomString(length: number) {
  let result = "";
  const characters =
    "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";
  const charactersLength = characters.length;
  for (let i = 0; i < length; i++) {
    result += characters.charAt(Math.floor(Math.random() * charactersLength));
  }
  return result;
}

/**
 * 安全解析前后端可能传入的各类时间值（ISO/RFC3339、PostgreSQL 空格时间、YYYY-MM-DD、Unix 秒/毫秒、Date）。
 * 自动过滤空值、无效日期与 Go 零值时间（0001-01-01），避免页面出现 "NaN-NaN-NaN" 或 "1970-01-01"。
 */
export function parseDateSafe(input: unknown): Date | null {
  if (input === null || input === undefined || input === '' || typeof input === 'boolean') {
    return null;
  }
  let date: Date;
  if (input instanceof Date) {
    date = input;
  } else if (typeof input === 'number') {
    if (!Number.isFinite(input) || input <= 0) return null;
    date = new Date(input < 1e12 ? input * 1000 : input);
  } else if (typeof input === 'string') {
    const trimmed = input.trim();
    if (!trimmed || trimmed.startsWith('0001-01-01')) return null;
    if (/^\d{10,13}$/.test(trimmed)) {
      const n = Number(trimmed);
      date = new Date(n < 1e12 ? n * 1000 : n);
    } else if (/^\d{4}[-/]\d{1,2}[-/]\d{1,2}$/.test(trimmed)) {
      // 纯日期按本地日历零点解析，避免 JS 将 "YYYY-MM-DD" 按 UTC 零点解析产生跨天偏移
      const [y, m, d] = trimmed.split(/[-/]/).map(Number);
      date = new Date(y, m - 1, d, 0, 0, 0, 0);
    } else if (/^\d{4}[-/]\d{1,2}[-/]\d{1,2}\s+\d{1,2}:\d{2}(?::\d{2}(?:\.\d+)?)?$/.test(trimmed)) {
      // 兼容 Safari/WebKit：将 "YYYY-MM-DD HH:mm:ss" 转为 ISO 局部时间格式
      date = new Date(trimmed.replace(/\//g, '-').replace(/\s+/, 'T'));
    } else {
      date = new Date(trimmed);
    }
  } else {
    return null;
  }
  if (Number.isNaN(date.getTime()) || date.getFullYear() <= 1) {
    return null;
  }
  return date;
}

export function formatStringDate(date: any, fallback = ''): string {
  const data = parseDateSafe(date);
  if (!data) return fallback;
  const year = data.getFullYear();
  const month = String(data.getMonth() + 1).padStart(2, '0');
  const day = String(data.getDate()).padStart(2, '0');
  const hour = String(data.getHours()).padStart(2, '0');
  const minute = String(data.getMinutes()).padStart(2, '0');
  const second = String(data.getSeconds()).padStart(2, '0');
  return `${year}-${month}-${day} ${hour}:${minute}:${second}`;
}

export function formatDateTime(date: unknown, fallback = '—'): string {
  return formatStringDate(date, fallback);
}

export function formatDateOnly(date: unknown, fallback = '—'): string {
  const data = parseDateSafe(date);
  if (!data) return fallback;
  const year = data.getFullYear();
  const month = String(data.getMonth() + 1).padStart(2, '0');
  const day = String(data.getDate()).padStart(2, '0');
  return `${year}-${month}-${day}`;
}
/** Returns true when the file exceeds the deploy-time upload limit. */
export function fileSizeVerification(file: Pick<File, 'size'>, silent = false) {
  if (file.size <= MAX_FILE_SIZE_BYTES) return false;
  if (!silent) {
    MessagePlugin.error(i18n.global.t('error.fileSizeExceeded', { size: MAX_FILE_SIZE_MB }));
  }
  return true;
}

/**
 * Returns true when the file should be **rejected**.
 * @param validTypes - override the default extension whitelist with a dynamic set (e.g. from engine registry).
 */
export function kbFileTypeVerification(file: any, silent = false, validTypes?: Set<string> | string[]) {
  if (shouldRejectKnowledgeFileType(file.name, validTypes)) {
    if (!silent) {
      MessagePlugin.error(i18n.global.t('error.unsupportedFileType'));
    }
    return true;
  }
  return fileSizeVerification(file, silent);
}
