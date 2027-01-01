// The script of all pages. Each part runs where its element is. Text goes on a
// page only with textContent, and a page that changed is loaded again.
"use strict";

function byId(id) { return document.getElementById(id); }

function encode(buffer) {
  var s = "";
  new Uint8Array(buffer).forEach(function (b) { s += String.fromCharCode(b); });
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function decode(text) {
  var s = atob(text.trim().replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(s, function (c) { return c.charCodeAt(0); });
}

// post sends a form and returns the text of the answer. It throws an Error
// with words for the user. The app answers a refusal in plain text.
async function post(path, fields) {
  var resp, text;
  try {
    resp = await fetch(path, { method: "POST", body: new URLSearchParams(fields), redirect: "error", cache: "no-store" });
    text = await resp.text();
  } catch (e) { throw new Error("The computer did not answer. Load this page again."); }
  if (resp.ok) { return text; }
  var ours = (resp.headers.get("Content-Type") || "").startsWith("text/plain") && text.length < 200;
  throw new Error(ours ? text : "Something went wrong. Load this page again.");
}

// The open page. It asks for its state and loads itself again when that changed.
var leaving = false;

function watch() {
  var misses = 0, asking = false;
  history.replaceState(null, "", location.pathname); // what the page says once is not said again
  async function look() {
    if (document.hidden || asking || leaving) { return; }
    asking = true;
    try {
      var resp = await fetch(location.pathname, { headers: { "X-State": "1" }, redirect: "manual", cache: "no-store" });
      var state = resp.ok ? await resp.text() : "";
      if (!leaving && (resp.type === "opaqueredirect" || (resp.ok && state !== document.body.dataset.state))) {
        leaving = true;
        location.reload();
      }
      misses = resp.ok ? 0 : misses + 1;
    } catch (e) { misses++; }
    asking = false;
    byId("offline").hidden = misses < 2;
  }
  setInterval(look, 4000);
  document.addEventListener("visibilitychange", look);
}

// The answer. Allow is a press and hold. A key or a screen reader makes a click
// without a press, and then a second one confirms.
function answer(form) {
  var HOLD = 1000, AGAIN_AFTER = 700, AGAIN_UNTIL = 10000;
  var allow = byId("allow"), hint = byId("hint");
  var timer = 0, pointer = null, pressed = false, asked = 0;

  form.addEventListener("submit", function (e) {
    if (leaving) { e.preventDefault(); return; }
    leaving = true;
  });
  if (!allow) { return; }

  function say(text) { hint.textContent = text; }
  function calm(text) {
    clearTimeout(timer);
    pointer = null;
    allow.classList.remove("held");
    say(text || "Hold Allow for one second.");
  }
  function send() {
    if (leaving || allow.disabled) { return; }
    leaving = true;
    allow.disabled = true;
    say("Sending.");
    var word = document.createElement("input");
    word.type = "hidden";
    word.name = "answer";
    word.value = "allow";
    form.appendChild(word);
    form.submit();
  }

  // The bar covers the lower edge of the window, so the end has to be above it.
  say("Read to the end to allow.");
  var covered = getComputedStyle(form).position === "sticky" ? form.offsetHeight : 0;
  var seen = new IntersectionObserver(function (list) {
    if (!list.some(function (e) { return e.isIntersecting; })) { return; }
    seen.disconnect();
    allow.disabled = false;
    calm();
  }, { rootMargin: "0px 0px -" + covered + "px 0px", threshold: 1 });
  seen.observe(byId("end"));

  // The press that a screen reader makes up has no size.
  function madeUp(e) {
    return (e.width === 0 && e.height === 0) ||
      (e.width === 1 && e.height === 1 && e.pressure === 0 && e.pointerType === "mouse");
  }
  allow.addEventListener("pointerdown", function (e) {
    if (madeUp(e)) { return; }
    pressed = true;
    if (pointer !== null || !e.isPrimary || e.button !== 0) { calm(); return; }
    pointer = e.pointerId;
    allow.classList.add("held");
    say("Keep holding.");
    timer = setTimeout(send, HOLD);
  });
  document.addEventListener("pointermove", function (e) {
    if (e.pointerId !== pointer) { return; }
    var box = allow.getBoundingClientRect();
    if (e.clientX < box.left || e.clientX > box.right || e.clientY < box.top || e.clientY > box.bottom) { calm(); }
  });
  ["pointerup", "pointercancel"].forEach(function (name) {
    document.addEventListener(name, function (e) { if (e.pointerId === pointer && !leaving) { calm(); } });
  });
  window.addEventListener("blur", function () { if (!leaving && pointer !== null) { calm(); } });
  document.addEventListener("visibilitychange", function () { if (!leaving && pointer !== null) { calm(); } });
  allow.addEventListener("contextmenu", function (e) { e.preventDefault(); });

  // A key that is held down must not confirm by itself.
  allow.addEventListener("keydown", function (e) { if (e.repeat) { e.preventDefault(); } });
  allow.addEventListener("click", function (e) {
    var own = pressed && e.detail !== 0;
    pressed = false;
    if (own || leaving) { return; }
    var wait = performance.now() - asked;
    if (asked && wait < AGAIN_AFTER) { return; }
    if (asked && wait < AGAIN_UNTIL) { send(); return; }
    asked = performance.now();
    say("Press Allow again to confirm.");
  });
}

// passkey runs one button of the pages before the sign-in.
function passkey(form, work) {
  var button = form.querySelector("button"), say = byId("say");
  if (!window.PublicKeyCredential) {
    say.textContent = "This browser has no passkeys. Use the phone's own browser.";
    return;
  }
  button.disabled = false;
  form.addEventListener("submit", async function (e) {
    e.preventDefault();
    button.disabled = true;
    say.textContent = "Wait for your phone to ask.";
    try {
      await work();
      say.textContent = "";
    } catch (err) {
      // The browser's own errors have a DOMException's name.
      say.textContent = err instanceof DOMException ? "Cancelled. Nothing was sent." : err.message;
      button.disabled = false;
    }
  });
}

function signIn(form) {
  var token = form.dataset.token;
  passkey(form, async function () {
    var challenge = await post("/sign-in/challenge", { token: token });
    var made = await navigator.credentials.get({ publicKey: {
      challenge: decode(challenge), rpId: form.dataset.rp, userVerification: "required", timeout: 120000
    } });
    await post("/sign-in", {
      token: token, id: encode(made.rawId), client: encode(made.response.clientDataJSON),
      auth: encode(made.response.authenticatorData), signature: encode(made.response.signature)
    });
    location.replace("/");
  });
}

function pair(form) {
  var token = form.dataset.token, code = byId("code");
  var ready = null, until = 0; // a passkey that is made and waits for the right code
  if (/^#[0-9A-Za-z]{20}$/.test(location.hash)) { code.value = location.hash.slice(1); }
  history.replaceState(null, "", location.pathname); // the code stays in no history
  passkey(form, async function () {
    if (!ready || Date.now() > until) {
      var challenge = await post("/pair/challenge", { token: token });
      var made = await navigator.credentials.create({ publicKey: {
        rp: { id: form.dataset.rp, name: "Ataniq" },
        user: { id: crypto.getRandomValues(new Uint8Array(16)), name: "Ataniq", displayName: "Ataniq" },
        challenge: decode(challenge),
        pubKeyCredParams: [{ type: "public-key", alg: -7 }],
        authenticatorSelection: { residentKey: "required", userVerification: "required" },
        attestation: "none", timeout: 120000
      } });
      ready = {
        token: token, id: encode(made.rawId), client: encode(made.response.clientDataJSON),
        auth: encode(made.response.getAuthenticatorData()), key: encode(made.response.getPublicKey())
      };
      until = Date.now() + 4 * 60000;
    }
    var words = await post("/pair", Object.assign({ code: code.value }, ready));
    words.split(" ").forEach(function (word) {
      var li = document.createElement("li");
      li.textContent = word;
      byId("words").appendChild(li);
    });
    form.hidden = true;
    byId("paired").hidden = false;
  });
}

// Notices for this phone. The browser asks for permission only inside a tap.
function notices(box) {
  var on = byId("notices-on"), off = byId("notices-off"), say = byId("notices-say");
  function show(is, text) {
    on.hidden = is;
    off.hidden = !is;
    on.disabled = off.disabled = false;
    say.textContent = text || (is ? "Notices are on for this phone." : "Notices are off for this phone.");
  }
  function save(sub) {
    return post("/notices/on", {
      token: box.dataset.token, endpoint: sub.endpoint,
      p256dh: encode(sub.getKey("p256dh")), auth: encode(sub.getKey("auth"))
    });
  }
  // The address of a service worker goes through a policy that knows only this one.
  function worker() {
    if (!window.trustedTypes) { return "/sw.js"; }
    return trustedTypes.createPolicy("phone-sw", { createScriptURL: function () { return "/sw.js"; } }).createScriptURL("");
  }
  if (navigator.standalone === false) {
    say.textContent = "On this phone notices need the Home Screen: tap Share, then Add to Home Screen, and open Ataniq there.";
    return;
  }
  if (!("serviceWorker" in navigator && "PushManager" in window && "Notification" in window)) {
    say.textContent = "This browser has no notices.";
    return;
  }
  var ready = navigator.serviceWorker.register(worker(), { scope: "/" }).then(function () { return navigator.serviceWorker.ready; });

  ready.then(async function (reg) {
    var sub = await reg.pushManager.getSubscription();
    if (sub && encode(sub.options.applicationServerKey) !== box.dataset.key) { // of a computer that was set up again
      await sub.unsubscribe();
      sub = null;
    }
    if (sub) { await save(sub); } // the computer may have lost it
    show(!!sub);
  }).catch(function () { show(false); });

  on.addEventListener("click", async function () {
    on.disabled = true;
    var sub = null;
    try {
      if (await Notification.requestPermission() !== "granted") {
        show(false, "The phone does not allow notices. Change that in its settings.");
        return;
      }
      sub = await (await ready).pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: decode(box.dataset.key) });
      await save(sub);
      show(true);
    } catch (e) {
      if (sub) { await sub.unsubscribe().catch(function () {}); }
      show(false, "Notices could not be turned on. Try again later.");
    }
  });
  off.addEventListener("click", async function () {
    off.disabled = true;
    try {
      var sub = await (await ready).pushManager.getSubscription();
      if (sub) {
        await post("/notices/off", { token: box.dataset.token, endpoint: sub.endpoint });
        await sub.unsubscribe();
      }
      show(false);
    } catch (e) { show(true, "Notices could not be turned off. Try again later."); }
  });
}

[["answer", answer], ["sign-in", signIn], ["pair", pair], ["notices", notices]].forEach(function (p) {
  var box = byId(p[0]);
  if (box) { p[1](box); }
});
if (document.querySelector("[data-live]")) { watch(); }
// A page that the browser kept is old, and its buttons may have been used.
window.addEventListener("pageshow", function (e) { if (e.persisted) { location.reload(); } });
