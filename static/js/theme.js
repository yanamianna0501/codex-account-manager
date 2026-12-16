try {
  document.documentElement.dataset.theme = localStorage.getItem('codex-theme') || 'light'
} catch { document.documentElement.dataset.theme = 'light' }
