// 首屏防闪烁主题初始化脚本（外置以移除 index.html 内联脚本，便于渐进收紧 CSP）
(function () {
  var t =
    localStorage.getItem('infohub_theme') ||
    localStorage.getItem('WeKnora_theme') ||
    'light';
  if (t === 'system') {
    t = window.matchMedia('(prefers-color-scheme:dark)').matches ? 'dark' : 'light';
  }
  document.documentElement.setAttribute('theme-mode', t);
  var bg = t === 'dark' ? '#181818' : '#eee';
  document.documentElement.style.background = bg;
  document.documentElement.style.minHeight = '100%';
  document.documentElement.style.colorScheme = t === 'dark' ? 'dark' : 'light';
  function applyBody() {
    if (document.body) {
      document.body.style.background = bg;
      document.body.style.minHeight = '100%';
    }
    var el = document.getElementById('app');
    if (el) {
      el.style.background = bg;
      el.style.minHeight = '100%';
    }
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', applyBody, { once: true });
  } else {
    applyBody();
  }
})();
