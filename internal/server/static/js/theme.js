// Applies the saved theme before the page paints (no inline scripts, so a
// strict Content-Security-Policy stays possible).
document.documentElement.dataset.theme = localStorage.getItem("hytte-theme") || "dark";
