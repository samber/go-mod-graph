/* Theme toggle of the server-rendered pages. Same storage key and <html> classes as the SPA (useDarkMode.ts). */
(function () {
  var KEY = 'go-mod-graph.darkMode';
  var root = document.documentElement;
  var systemDark = function () { return window.matchMedia('(prefers-color-scheme: dark)').matches; };
  var apply = function (dark) {
    root.classList.toggle('dark', dark);
    root.classList.toggle('light', !dark);
  };
  var isDark = function () {
    if (root.classList.contains('dark')) return true;
    if (root.classList.contains('light')) return false;
    return systemDark();
  };
  var stored = null;
  try { stored = localStorage.getItem(KEY); } catch (e) { /* storage blocked: follow the system theme */ }
  if (stored !== null) apply(stored === 'true');
  root.classList.add('js');
  var button = document.getElementById('theme-toggle');
  if (!button) return;
  button.addEventListener('click', function () {
    var next = !isDark();
    apply(next);
    try { localStorage.setItem(KEY, String(next)); } catch (e) { /* choice lasts for this page only */ }
  });
})();
