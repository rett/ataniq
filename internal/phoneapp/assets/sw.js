// The service worker shows a notice and opens the list when it is tapped. It
// handles no request and keeps nothing. Of a push it takes only a number, and 0 is
// a test.
"use strict";

self.addEventListener("push", function (event) {
  var n = -1, tag = "questions";
  try { n = event.data.json().n; } catch (e) { /* the plain text below */ }
  var text = "Questions wait";
  if (n === 0) { text = "This is a test. Notices work."; tag = "test"; }
  if (n === 1) { text = "1 question waits"; }
  if (Number.isInteger(n) && n > 1 && n < 1000) { text = n + " questions wait"; }
  event.waitUntil(self.registration.showNotification(text, { tag: tag, renotify: true, icon: "/icon-180.png" }));
});

// A window that this worker does not control cannot be sent to the list. Then
// the list opens in a new one.
self.addEventListener("notificationclick", function (event) {
  event.notification.close();
  event.waitUntil(self.clients.matchAll({ type: "window", includeUncontrolled: true }).then(function (list) {
    if (!list.length) { return self.clients.openWindow("/"); }
    return list[0].navigate("/").then(function (w) { return w && w.focus(); });
  }).catch(function () { return self.clients.openWindow("/"); }));
});
