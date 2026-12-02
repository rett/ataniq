// The service worker of the seat's notices. It does two things: it shows a
// notification when a push arrives, and it opens the Cards list when the
// notification is tapped. It has no handler for requests, keeps nothing in
// any store and loads no other script; the page registers it and nothing
// more is asked of it.
//
// A notice never acts on a card and carries nothing of one. The push
// holds at most {"n": N}, how many cards wait, or {"w": KIND}, a notice of
// the authority host's witness, and this worker reads that one member and
// shows it as text it made itself: for a witness notice, the fixed text of
// its kind from the table below, and "Check the authority host" for a kind
// the table does not hold. A push that holds anything else (another member,
// another type, no body, a body that is not JSON) shows the plain text. The
// notification has no buttons and no data, and a tap opens the Cards list, a
// fixed address, whatever the push said (the seat has no page of the
// witness's).
"use strict";

var PLAIN = "Cards are waiting";
var SUFFIX = " waiting";
var CARDS_PATH = "/cards/";
var TAG = "waiting";
var MAX_N = 999;

// The witness's notices: each kind and the one text shown for it, in their
// fixed order. The tag of a notice is WITNESS_TAG_PREFIX and its kind, so a
// notice replaces only one of its own kind; a kind not in the table shows
// WITNESS_FALLBACK with the tag WITNESS_TAG.
var WITNESS_TEXTS = [
  ["test", "Witness notices reach this phone"],
  ["reclaim", "Home session reclaimed: acknowledge at the authority host"],
  ["reclaim-resumed", "Home session reclaimed with a resumed change: acknowledge at the authority host"],
  ["claim-after-yield", "Home restarted after a clean stop: acknowledge at the authority host"],
  ["hold", "An ownership change waits for your acknowledgement at the authority host"]
];
var WITNESS_FALLBACK = "Check the authority host";
var WITNESS_TAG = "witness";
var WITNESS_TAG_PREFIX = "witness-";

// witnessNotice is the text and tag of a witness notice of kind w: the
// table's text when w is a string the table holds, and the fallback for
// every other value.
function witnessNotice(w) {
  if (typeof w === "string") {
    for (var i = 0; i < WITNESS_TEXTS.length; i++) {
      if (WITNESS_TEXTS[i][0] === w) {
        return { title: WITNESS_TEXTS[i][1], tag: WITNESS_TAG_PREFIX + WITNESS_TEXTS[i][0] };
      }
    }
  }
  return { title: WITNESS_FALLBACK, tag: WITNESS_TAG };
}

// noticeOf is the text and tag to show for a push: "N waiting" when the body
// is an object whose one member is n, an integer 0 to 999; a witness notice
// when it is an object whose one member is w; and the plain text, with the
// tag of the cards, for every other push.
function noticeOf(event) {
  var plain = { title: PLAIN, tag: TAG };
  try {
    var body = event.data.json();
    if (body !== null && typeof body === "object" && !Array.isArray(body)) {
      var names = Object.keys(body);
      if (names.length === 1 && names[0] === "n") {
        var n = body.n;
        if (typeof n === "number" && Number.isInteger(n) && n >= 0 && n <= MAX_N) {
          return { title: String(n) + SUFFIX, tag: TAG };
        }
      }
      if (names.length === 1 && names[0] === "w") {
        return witnessNotice(body.w);
      }
    }
  } catch (e) {
    return plain;
  }
  return plain;
}

self.addEventListener("push", function (event) {
  var shown = noticeOf(event);
  event.waitUntil(self.registration.showNotification(shown.title, { tag: shown.tag, renotify: false }));
});

// openCards takes a window of this origin that is open, if there is one, to
// the Cards list and focuses it; otherwise it opens a window on the list.
// The windows asked for include those the worker does not control (the page
// that registered it stays uncontrolled until it is loaded again, and the
// worker does not take control of it), so a tap works at the first notice too. Such a
// window cannot be navigated by a worker, so navigate() comes first, before
// anything that uses up the tap's one permission to show a window, and when
// it is refused the list is opened in a window of its own. Only a window that
// was navigated is focused.
function openCards() {
  return self.clients.matchAll({ type: "window", includeUncontrolled: true }).then(function (windows) {
    if (windows.length > 0) {
      return windows[0].navigate(CARDS_PATH).then(function (w) {
        return w ? w.focus() : w;
      });
    }
    return self.clients.openWindow(CARDS_PATH);
  }).catch(function () {
    return self.clients.openWindow(CARDS_PATH);
  });
}

self.addEventListener("notificationclick", function (event) {
  event.notification.close();
  event.waitUntil(openCards());
});
