// 首屏主题初始化：同步脚本在样式表与 React 挂载前定色，避免亮暗闪烁。
// 逻辑必须与 src/theme/index.ts 的偏好键和 dark class 行为保持一致。
try {
  var p = localStorage.getItem("aigate.ui.theme");
  var dark = p === "dark" || (p !== "light" && window.matchMedia && matchMedia("(prefers-color-scheme: dark)").matches);
  if (dark) document.documentElement.classList.add("dark");
  document.documentElement.style.colorScheme = dark ? "dark" : "light";
} catch (e) {}
