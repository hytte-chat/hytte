// The offline page (served by the service worker when there's no network):
// reload as soon as the server answers again.
(function () {
"use strict";
var retry = document.getElementById("offline-retry");
function attempt() {
  fetch("/static/images/favicon.svg?ping=" + Date.now(), { cache: "no-store" })
    .then(function (r) { if (r.ok && r.headers.get("Content-Type") === "image/svg+xml") location.reload(); })
    .catch(function () {});
}
retry.addEventListener("click", function () { location.reload(); });
window.addEventListener("online", attempt);
setInterval(attempt, 10000);
})();
