// Runs before first paint so the page never flashes the wrong theme.
(function () {
  var t = null;
  try { t = localStorage.getItem('oncall_theme'); } catch (e) { /* private mode */ }
  document.documentElement.dataset.theme = t === 'light' || t === 'dark' ? t : 'dark';
})();
