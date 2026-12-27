// Decide: approve or deny the card this page shows, with one fresh passkey
// assertion for each decision the owner taps. Only the Card page loads this
// script. The seat keeps the decision server-side; the browser sends only
// the id of this page's form, the action, the indexes of the flagged paths
// signed off, the reason, and then the assertion. The form's id ties the tap
// to the card this page shows: a page left open after the card was replaced
// is told to look again, before any challenge is asked. Nothing is sent by itself, nothing is sent twice, and
// nothing is kept to send later. No dependency; every text put on the page
// is set with textContent, never as markup.
//
// Approve and Deny are two steps: a tap, and the confirmation. On a page whose
// Approve has data-hold (a card that only allows a desk operation) Approve is
// also one press and hold. A press that lasts longer than a tap asks the
// challenge once, and letting go of a hold that says it is ready asks the
// passkey. A tap, of a finger or a key, opens the two steps, with a challenge of
// its own. Any other end of a press sends nothing and drops its challenge. A
// phone that refuses the passkey at once, before it asked, gets the two steps.
"use strict";
(function () {
  var mount = document.documentElement.dataset.mount || "";
  var root = document.getElementById("decide");
  if (!root) { return; }
  var statusEl = document.getElementById("decide-status");
  var approveBtn = document.getElementById("approve");
  var denyBtn = document.getElementById("deny");
  var reasonEl = document.getElementById("reason");
  var reasonLabel = document.getElementById("reason-label");
  var signoffs = document.getElementById("signoffs");
  var boxes = Array.prototype.slice.call(root.querySelectorAll("input.signoff"));
  var confirmEl = document.getElementById("confirm");
  var confirmAction = document.getElementById("confirm-action");
  var confirmDoing = document.getElementById("confirm-doing");
  var goBtn = document.getElementById("confirm-go");
  var cancelBtn = document.getElementById("confirm-cancel");
  var orEl = document.getElementById("or");
  var look = document.getElementById("look");
  // The hold's own parts, on a page that has them.
  var holds = !!approveBtn && !!approveBtn.dataset.hold;
  var holdFacts = document.getElementById("hold-facts");
  var holdFill = document.getElementById("hold-fill");
  var holdSay = document.getElementById("hold-say");
  var holdNote = document.getElementById("hold-note");
  var card = root.dataset.card;
  var form = root.dataset.form;

  // The page's own words, for what happens in the browser. The seat's
  // answers carry their own fixed words, in "say".
  var SAY = {
    ready: "Approve or deny. Nothing is sent until you confirm with your passkey.",
    asking: "Asking the desk for this decision's challenge.",
    check: "Check the card, then confirm with your passkey.",
    waiting: "Waiting for your phone to ask for your face, finger or passcode.",
    sending: "Sending the decision.",
    cancelled: "Cancelled. Nothing was sent.",
    expired: "This took too long. Tap again.",
    unreachable: "The seat cannot be reached. Nothing was sent.",
    unknown: "Decision sent. Outcome unknown.",
    unsupported: "This browser cannot use a passkey. Decide at the desk.",
    site_refused: "The browser refused this site's name for a passkey. Nothing was sent.",
    reason_long: "The reason is longer than 500 bytes. Shorten it, then tap Deny again.",
    failed: "Something went wrong. Look at the card again.",
    hold_ready: "Hold the button to approve, or tap it for two steps. Nothing is sent before your passkey check.",
    hold_wait: "Keep holding.",
    hold_release: "Release to approve.",
    hold_early: "Released too early. Nothing was sent. Hold longer, until the button says Release to approve, or tap it for two steps.",
    hold_cancelled: "Cancelled. Nothing was sent. You can also tap the button to approve in two steps.",
    hold_off: "You moved off the button. Nothing was sent.",
    hold_scrolled: "The page moved. Nothing was sent.",
    hold_second: "Another finger or key stopped the hold. Nothing was sent.",
    hold_button: "The mouse button changed. Nothing was sent.",
    hold_away:"The hold was interrupted. Nothing was sent.",
    hold_stale: "The card changed. Nothing was sent.",
    hold_long: "This was held for too long. Nothing was sent. Hold the button again, or tap it.",
    hold_late: "This took too long. Nothing was sent. Hold the button again, or tap it.",
    unasked: "Your phone did not ask for your passkey. Nothing was sent. Check the card, then confirm with the button."
  };
  // The seat's own words for these say to tap, or that there were too many taps.
  // On a page with a button to hold these stand in their place, by the seat's
  // code: they fit a hold, a tap and Deny.
  var TRY = {
    challenge_expired: "This took too long. Try again.",
    challenge_stale: "This took too long, or the card changed. Look at the card, then try again.",
    rate_limited: "Too many tries. Wait a minute, then try again."
  };
  // What the page asks for, in its own fixed words: "start", or "card" on a
  // page that names nothing.
  var what = root.dataset.what || "card";
  var ACTIONS = {
    approve: ["Approve this " + what + "?", "Approve with your passkey", "You are approving"],
    deny: ["Deny this " + what + "?", "Deny with your passkey", "You are denying"]
  };
  // The answers to a decision after which the owner may tap again: nothing
  // was decided and the card is as it was.
  var AGAIN = { challenge_expired: true, challenge_stale: true, assertion_refused: true, desk_busy: true, daemon_unavailable: true, rate_limited: true, decisions_inhibited: true };

  var busy = false;
  // pending is the one challenge the next confirm tap may use; a tap takes
  // it, so one challenge is signed at most once.
  var pending = null;

  // A hold is complete after HOLD_MS; one shorter than TAP_MS was a plain tap,
  // which opens the confirmation.
  var HOLD_MS = 800;
  var TAP_MS = 300;
  // A hold that says it may be released waits READY_MS for that, and no longer.
  var READY_MS = 10000;
  // A passkey call refused sooner than UNASKED_MS was not answered by the owner:
  // the phone never asked.
  var UNASKED_MS = 700;
  // The confirm button takes no click for SETTLE_MS after it appears: a second
  // quick tap, or a click that comes late, was not made for it. shown is when it
  // appeared last.
  var SETTLE_MS = 700;
  var shown = 0;
  // hold is the one press that goes on: its pointer and where that is, or its
  // key; when it began; whether its challenge was asked; that challenge, once it
  // is there; and whether, and since when, the button says that it may be
  // released. Its challenge ends with it.
  var hold = null;
  var frame = 0;
  // clickBy is until when a click is the end of a finger's or a mouse's own
  // press, which was answered as it ended: without a limit while the press goes
  // on, for CLICK_MS after it, and not at all when no such press was there.
  var CLICK_MS = 500;
  var clickBy = 0;

  // say puts the page's words on its one status line. While a button to hold is
  // shown that line is the one right under it, which the finger has in view.
  function say(text) {
    var near = holds && !approveBtn.hidden;
    if (holds) { holdNote.textContent = near ? text : ""; }
    statusEl.textContent = near ? "" : text;
  }

  function allSigned() {
    return boxes.every(function (b) { return b.checked; });
  }

  // stale says the live refresh script found this page's card changed or
  // gone: the controls stay disabled, whatever else happens here.
  function stale() { return document.documentElement.dataset.stale === "yes"; }

  function refresh() {
    if (approveBtn) { approveBtn.disabled = stale() || busy || !allSigned(); }
    if (denyBtn) { denyBtn.disabled = stale() || busy; }
    // The confirm button is an offer as well: a stale page keeps it off.
    if (stale()) { goBtn.disabled = true; }
  }

  function showForm(on) {
    [approveBtn, orEl, denyBtn, reasonEl, reasonLabel, signoffs].forEach(function (el) { if (el) { el.hidden = !on; } });
    if (holdFacts) { holdFacts.hidden = !on; }
  }

  // back leaves the card as it was: the form again, nothing pending.
  function back(text) {
    pending = null;
    busy = false;
    delete document.documentElement.dataset.sent;
    confirmEl.hidden = true;
    goBtn.disabled = stale();
    cancelBtn.disabled = false;
    showForm(true);
    refresh();
    say(text);
  }

  // onlyLook ends the page's part: no form and no confirm, only "Look
  // again", which reads the card afresh.
  function onlyLook(text) {
    pending = null;
    busy = true;
    showForm(false);
    confirmEl.hidden = true;
    statusEl.classList.add("answer");
    say(text);
    look.hidden = false;
  }

  function b64e(buf) {
    var a = new Uint8Array(buf), s = "";
    for (var i = 0; i < a.length; i++) { s += String.fromCharCode(a[i]); }
    return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function b64d(str) {
    var s = String(str).replace(/-/g, "+").replace(/_/g, "/");
    while (s.length % 4) { s += "="; }
    var raw = atob(s), a = new Uint8Array(raw.length);
    for (var i = 0; i < raw.length; i++) { a[i] = raw.charCodeAt(i); }
    return a;
  }

  // The one fetch helper, as on the login page. A failure is thrown as
  // {code, say}: the seat's code and words, or "network" when no answer
  // came.
  async function post(path, body) {
    var resp;
    try {
      resp = await fetch(mount + path, {
        method: "POST", credentials: "same-origin", cache: "no-store", referrer: "", referrerPolicy: "strict-origin",
        headers: { "Content-Type": "application/json" }, body: JSON.stringify(body)
      });
    } catch (e) { throw { code: "network" }; }
    var data = null;
    try { data = await resp.json(); } catch (e) { /* a body that is not JSON is a failure below */ }
    if (!resp.ok || !data) {
      throw {
        code: data && typeof data.error === "string" ? data.error : "failed",
        say: data && typeof data.say === "string" ? data.say : ""
      };
    }
    return data;
  }

  function supported() {
    return !!(window.PublicKeyCredential && navigator.credentials && navigator.credentials.get);
  }

  // inTurn runs one question for a challenge after the last one was answered:
  // the seat keeps the challenge it drew last, so the answer to a press that
  // was dropped must not come after a newer one's.
  var last = Promise.resolve();
  function inTurn(question) {
    var next = last.then(question);
    last = next.then(function () {}, function () {});
    return next;
  }

  // challenge asks the seat for the challenge of one decision.
  async function challenge(action) {
    var body = { card: card, form: form, action: action, signed_off: [], reason: "" };
    if (action === "approve") {
      body.signed_off = boxes.filter(function (b) { return b.checked; }).map(function (b) { return Number(b.value); });
    } else if (reasonEl) {
      body.reason = reasonEl.value;
      if (new TextEncoder().encode(body.reason).length > 500) { throw { code: "reason_long", say: SAY.reason_long }; }
    }
    var ch = await post("/api/decide-challenge", body);
    if (typeof ch.challenge_id !== "string" || typeof ch.challenge !== "string" || ch.action !== action ||
        !Array.isArray(ch.allow) || ch.allow.length !== 1 || typeof ch.expires_in !== "number") {
      throw { code: "failed" };
    }
    return {
      id: ch.challenge_id, challenge: b64d(ch.challenge), allow: b64d(ch.allow[0]), action: action,
      deadline: Date.now() + ch.expires_in * 1000
    };
  }

  // ask asks for the challenge, and shows what it is for before the passkey is
  // asked. unusual, when given, are the words of a hold whose passkey the phone did not
  // ask: they stand in place of the usual ones, and a card that changed since
  // gets no confirmation.
  async function ask(action, unusual) {
    pending = await inTurn(function () { return challenge(action); });
    if (unusual && stale()) { throw { code: "stale", say: SAY.hold_stale }; }
    showForm(false);
    confirmAction.textContent = ACTIONS[action][0];
    goBtn.textContent = ACTIONS[action][1];
    if (confirmDoing) { confirmDoing.textContent = ACTIONS[action][2]; }
    // The last button keeps the look of the button tapped: Deny its outline.
    goBtn.classList.toggle("deny", action === "deny");
    confirmEl.hidden = false;
    shown = performance.now();
    say(unusual || SAY.check);
    // The heading takes the focus, so that it is read first and no key press
    // or second tap lands on a button that decides.
    confirmAction.focus();
  }

  // words are those of a refusal of the seat, or "" when it gave none.
  function words(e) { return (holds && TRY[e.code]) || e.say || ""; }

  // refused says why no challenge came. Of a hold it also says that nothing
  // was sent, unless an earlier decision of the card may have been.
  function refused(e, held) {
    e = e || {};
    var text = e.code === "network" ? SAY.unreachable : words(e) || SAY.failed;
    if (held && e.code !== "sent_unknown" && text.indexOf("Nothing was sent.") < 0) { text += " Nothing was sent."; }
    if (e.code === "key_revoked" || e.code === "session_ended" || e.code === "sent_unknown" || e.code === "look_again" || e.code === "card_changed") {
      onlyLook(text);
      return;
    }
    back(text);
  }

  // start opens the two steps. While a request, a hold or a confirmation goes on
  // it does nothing.
  function start(action, unusual) {
    if (busy || hold || pending || stale()) { return; }
    busy = true;
    refresh();
    say(SAY.asking);
    ask(action, unusual).then(function () { busy = false; }, function (e) { refused(e, !!unusual); });
  }

  // unasked opens the confirmation after a hold whose passkey call was refused
  // before the owner can have answered. A phone may not take the end of a long
  // press for a gesture of the user; the confirmation's button is a plain tap.
  // The card is first as it was, and the challenge of the hold is not used again.
  function unasked() {
    if (stale()) { back(SAY.hold_stale); return; }
    back(SAY.unasked);
    start("approve", SAY.unasked);
  }

  // confirm asks the phone for one assertion over the pending challenge,
  // with user verification required and the session's one credential
  // allowed, and sends it once. held says that the release of a hold asks.
  async function confirm(p, held) {
    if (Date.now() >= p.deadline) { back(holds ? TRY.challenge_expired : SAY.expired); return; }
    say(SAY.waiting);
    var cred;
    var began = performance.now();
    try {
      cred = await navigator.credentials.get({ publicKey: {
        challenge: p.challenge,
        rpId: root.dataset.rpId,
        allowCredentials: [{ type: "public-key", id: p.allow }],
        userVerification: "required",
        timeout: Math.max(1000, Math.min(120000, p.deadline - Date.now()))
      } });
    } catch (e) {
      if (e && e.name === "NotSupportedError") { back(SAY.unsupported); return; }
      if (e && e.name === "SecurityError") { back(SAY.site_refused); return; }
      if (held && e && e.name === "NotAllowedError" && performance.now() - began < UNASKED_MS) { unasked(); return; }
      back(held ? SAY.hold_cancelled : SAY.cancelled); // NotAllowedError: cancelled, timed out, or no consent
      return;
    }
    if (!cred || !cred.response) { back(held ? SAY.hold_cancelled : SAY.cancelled); return; }
    var r = cred.response;
    say(SAY.sending);
    var out;
    try {
      out = await post("/api/decide", {
        challenge_id: p.id,
        credential_id: b64e(cred.rawId),
        client_data_json: b64e(r.clientDataJSON),
        authenticator_data: b64e(r.authenticatorData),
        signature: b64e(r.signature)
      });
    } catch (e) {
      e = e || {};
      // No answer, or one that leaves the outcome open: the decision may
      // have been taken. It is never sent again; the card is read again.
      if (e.code === "network" || !AGAIN[e.code]) { onlyLook(e.say || SAY.unknown); return; }
      back(words(e) || SAY.failed);
      return;
    }
    var line = typeof out.line === "string" ? out.line : "";
    var done = typeof out.say === "string" ? out.say : "";
    onlyLook(out.held ? line + "\n" + done : done + "\n" + line);
  }

  // decide takes one challenge to the passkey, at once: it is called inside the
  // tap or the release, and nothing is awaited before the phone is asked.
  function decide(p, held) {
    busy = true;
    // From here the card may be decided by this page: the live refresh
    // script, which finds it gone, does not say it was decided elsewhere.
    document.documentElement.dataset.sent = "yes";
    goBtn.disabled = true;
    cancelBtn.disabled = true;
    refresh();
    confirm(p, held).catch(function () { onlyLook(SAY.unknown); });
  }

  // letGo ends the press: its challenge goes with it, and the button is as it
  // was before.
  function letGo() {
    hold = null;
    cancelAnimationFrame(frame);
    approveBtn.dataset.hold = "idle";
    holdFill.value = 0;
    holdSay.textContent = "";
  }

  // drop ends a press that approves nothing, and says why.
  function drop(text) {
    letGo();
    refresh();
    say(text);
  }

  // over says whether the press is still on the button. A key has no place.
  function over(p) {
    if (p.key) { return true; }
    var r = approveBtn.getBoundingClientRect();
    return p.x >= r.left && p.x <= r.right && p.y >= r.top && p.y <= r.bottom;
  }

  // ended says why a press can no longer approve, or "" while it can.
  function ended(p) {
    if (stale()) { return SAY.hold_stale; }
    if (!over(p)) { return SAY.hold_off; }
    if (p.got && Date.now() >= p.got.deadline) { return SAY.hold_late; }
    if (p.ready && performance.now() - p.readySince >= READY_MS) { return SAY.hold_long; }
    return "";
  }

  // question asks for the challenge of a press, once.
  function question(p) {
    p.asked = true;
    inTurn(function () {
      if (hold !== p) { throw { code: "dropped" }; }
      return challenge("approve");
    }).then(function (got) {
      if (hold === p) { p.got = got; }
    }, function (e) {
      if (hold !== p) { return; }
      letGo();
      refused(e, true);
    });
  }

  // press begins a hold.
  function press(p) {
    if (busy || hold || pending || stale()) { return; }
    p.since = performance.now();
    p.asked = false;
    p.got = null;
    p.ready = false;
    hold = p;
    approveBtn.dataset.hold = "wait";
    holdSay.textContent = SAY.hold_wait;
    frame = requestAnimationFrame(show);
  }

  // show is one frame of the hold. It draws, and it asks for the press's
  // challenge, once, when the press has lasted longer than a tap. It never asks
  // the passkey and never sends: a complete hold with its challenge says that it
  // may be released, and waits for that, for READY_MS.
  function show() {
    var p = hold;
    if (!p) { return; }
    var why = ended(p);
    if (why) { drop(why); return; }
    var held = performance.now() - p.since;
    holdFill.value = Math.min(1, held / HOLD_MS);
    if (!p.asked && held >= TAP_MS) { question(p); }
    if (!p.ready && p.got && held >= HOLD_MS) {
      p.ready = true;
      p.readySince = performance.now();
      approveBtn.dataset.hold = "ready";
      holdSay.textContent = SAY.hold_release;
    }
    frame = requestAnimationFrame(show);
  }

  // release is the end of a press on the button. One that the button said may be
  // released goes on, with its own challenge, within this same event. One as short
  // as a tap, which has asked for nothing yet, opens the two steps.
  function release() {
    var p = hold;
    var why = ended(p);
    if (why) { drop(why); return; }
    if (performance.now() - p.since < TAP_MS) { letGo(); start("approve"); return; }
    if (!p.ready) { drop(SAY.hold_early); return; }
    letGo();
    decide(p.got, true);
  }

  // second ends the hold for another finger, button or key, wherever that lands.
  // stopper is that event: it begins no press of its own on the button.
  var stopper = null;
  function second(e) {
    if (!hold) { return; }
    stopper = e;
    drop(SAY.hold_second);
  }

  // assisted says that a press looks like the one a screen reader makes up for
  // an activation: it has no size, or that of a point without any pressure.
  function assisted(e) {
    return (e.width === 0 && e.height === 0) ||
      (e.width === 1 && e.height === 1 && e.pressure === 0 && e.pointerType === "mouse");
  }

  function holdKey(e) { return e.key === " " || e.key === "Enter"; }

  function setUpHold() {
    function away() { if (hold) { drop(SAY.hold_away); } }
    // These two see an event before the button does.
    document.addEventListener("pointerdown", second, true);
    document.addEventListener("keydown", function (e) { if (hold && !(e.repeat && e.key === hold.key)) { second(e); } }, true);
    approveBtn.addEventListener("pointerdown", function (e) {
      clickBy = assisted(e) && e !== stopper ? 0 : Infinity;
      if (!e.isPrimary || e.button !== 0 || e === stopper) { return; }
      press({ pointer: e.pointerId, x: e.clientX, y: e.clientY });
    });
    document.addEventListener("pointermove", function (e) {
      if (!hold || e.pointerId !== hold.pointer) { return; }
      // Another button of a mouse is no new press but a move, and so is the
      // return of a mouse whose button was let go outside the page.
      if (e.pointerType === "mouse" && e.buttons !== 1) { drop(SAY.hold_button); return; }
      hold.x = e.clientX;
      hold.y = e.clientY;
      if (!over(hold)) { drop(SAY.hold_off); }
    });
    document.addEventListener("pointerup", function (e) {
      if (clickBy) { clickBy = performance.now() + CLICK_MS; }
      if (!hold || e.pointerId !== hold.pointer) { return; }
      hold.x = e.clientX;
      hold.y = e.clientY;
      release();
    });
    document.addEventListener("pointercancel", function (e) {
      if (!hold || e.pointerId !== hold.pointer) { return; }
      clickBy = 0; // no click follows
      drop(SAY.hold_away);
    });
    // The browser's own click of a key is not taken: the hold is.
    approveBtn.addEventListener("keydown", function (e) {
      if (!holdKey(e) || e.ctrlKey || e.altKey || e.metaKey) { return; }
      e.preventDefault();
      if (!e.repeat && e !== stopper) { press({ key: e.key }); }
    });
    approveBtn.addEventListener("keyup", function (e) { if (holdKey(e)) { e.preventDefault(); } });
    document.addEventListener("keyup", function (e) { if (hold && hold.key && e.key === hold.key) { release(); } });
    approveBtn.addEventListener("blur", function () { if (hold && hold.key) { drop(SAY.hold_away); } });
    document.addEventListener("scroll", function () { if (hold) { drop(SAY.hold_scrolled); } }, true);
    document.addEventListener("visibilitychange", function () { if (document.hidden) { away(); } });
    window.addEventListener("blur", away);
    window.addEventListener("pagehide", away);
    // A long press opens no menu and selects nothing.
    approveBtn.addEventListener("contextmenu", function (e) { e.preventDefault(); });
    document.addEventListener("selectstart", function (e) { if (hold) { e.preventDefault(); } });
    // A click without a press is a screen reader's or a switch control's
    // activation: it opens the confirmation, as a tap does on the other pages.
    approveBtn.addEventListener("click", function (e) {
      var own = e.detail !== 0 && performance.now() < clickBy;
      clickBy = 0;
      if (!own) { start("approve"); }
    });
  }

  boxes.forEach(function (b) { b.addEventListener("change", refresh); });
  if (holds) {
    setUpHold();
  } else if (approveBtn) {
    approveBtn.addEventListener("click", function () { start("approve"); });
  }
  if (denyBtn) { denyBtn.addEventListener("click", function () { start("deny"); }); }
  cancelBtn.addEventListener("click", function () {
    if (!pending || busy) { return; }
    var tapped = pending.action !== "deny" ? approveBtn : denyBtn;
    back(SAY.cancelled);
    tapped.focus(); // the button that opened the confirmation, shown again
  });
  goBtn.addEventListener("click", function () {
    if (busy || stale() || !pending || performance.now() - shown < SETTLE_MS) { return; }
    var p = pending;
    pending = null;
    decide(p, false);
  });

  if (!supported()) {
    say(SAY.unsupported);
    return;
  }
  showForm(true);
  refresh();
  say(holds ? SAY.hold_ready : SAY.ready);
})();
