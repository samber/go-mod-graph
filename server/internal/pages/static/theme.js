/* Theme toggle of the server-rendered pages. Same storage key and <html> classes as the SPA (useDarkMode.ts).
   Dark is the default: only a stored "false" switches to light. */
(function () {
  var KEY = 'go-mod-graph.darkMode';
  var root = document.documentElement;
  var apply = function (dark) {
    root.classList.toggle('dark', dark);
    root.classList.toggle('light', !dark);
  };
  var stored = null;
  try { stored = localStorage.getItem(KEY); } catch (e) { /* storage blocked: keep the dark default */ }
  var dark = stored !== 'false';
  apply(dark);
  root.classList.add('js');
  var button = document.getElementById('theme-toggle');
  if (!button) return;
  button.addEventListener('click', function () {
    dark = !dark;
    apply(dark);
    try { localStorage.setItem(KEY, String(dark)); } catch (e) { /* choice lasts for this page only */ }
  });
})();
