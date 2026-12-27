package tests

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

const seatappDecideJS = "internal/seatapp/assets/decide.js"

// holdHarness runs the decide script on a stand-in for the Card page: the
// elements the script takes by id, events in the order a browser gives them
// (the document's capture, the element, the document), a clock that only the
// steps move, a seat that answers after a set time, and a passkey that notes
// inside which event it was asked. It reads one JSON object, {script, steps,
// hold}, from its standard input and prints what the page came to.
const holdHarness = `
const vm = require("vm"), fs = require("fs");
const input = JSON.parse(fs.readFileSync(0, "utf8"));
let now = 1000, inside = null, frames = [], later = [];
const asks = [], gets = [], sent = [];
class Node {
  constructor(id) {
    this.id = id; this.on = []; this.dataset = {}; this.hidden = false; this.disabled = false;
    this.textContent = ""; this.value = 0;
    this.classList = { add() {}, toggle() {} };
  }
  addEventListener(type, f, capture) { this.on.push({ type, f, capture: !!capture }); }
  querySelectorAll() { return []; }
  getBoundingClientRect() { return { left: 0, right: 300, top: 100, bottom: 152 }; }
  focus() { doc.activeElement = this; }
}
const el = {};
for (const id of ["decide", "decide-status", "approve", "deny", "confirm", "confirm-action", "confirm-doing",
  "confirm-go", "confirm-cancel", "or", "look"]) { el[id] = new Node(id); }
if (input.hold) {
  for (const id of ["hold-facts", "hold-fill", "hold-say", "hold-note"]) { el[id] = new Node(id); }
  el.approve.dataset.hold = "idle";
}
Object.assign(el.decide.dataset, { card: "cc-1", form: "f", what: "window", rpId: "seat.example" });
el.confirm.hidden = el.approve.hidden = el.deny.hidden = el.look.hidden = true;
const doc = new Node("document"), win = new Node("window");
doc.documentElement = new Node("html");
doc.getElementById = (id) => el[id] || null;
doc.hidden = false;
const seat = { delay: 20, expires: 60, answer: null, verdict: null, refuse: null, refusal: "NotAllowedError" };
const after = (ms, f) => later.push({ at: now + ms, f });
const answer = (ok, body) => ({ ok, json: async () => body });
const box = {
  window: win, document: doc, TextEncoder, Uint8Array, btoa, atob,
  Date: { now: () => now }, performance: { now: () => now },
  requestAnimationFrame: (f) => { frames.push(f); return frames.length; },
  cancelAnimationFrame: () => { frames = []; },
  navigator: { credentials: { get: (o) => {
    gets.push(inside + " " + o.publicKey.userVerification);
    const b = new Uint8Array([1]).buffer;
    const why = { name: seat.refusal };
    return seat.refuse === null ? Promise.resolve({ rawId: b, response: { clientDataJSON: b, authenticatorData: b, signature: b } })
      : new Promise((yes, no) => after(seat.refuse, () => no(why)));
  } } },
  fetch: (path, o) => new Promise((yes, no) => {
    const body = JSON.parse(o.body);
    if (path === "/api/decide") { sent.push(body.challenge_id); yes(seat.verdict ? answer(false, seat.verdict) : answer(true, { line: "Done.", say: "Sent.", held: false })); return; }
    asks.push(body.action);
    const id = "challenge " + asks.length, given = seat.answer;
    after(seat.delay, () => {
      if (given === "network") { no(new Error("no answer")); return; }
      if (given) { yes(answer(false, given)); return; }
      yes(answer(true, { challenge_id: id, challenge: "AAAA", allow: ["AAAA"], action: body.action, expires_in: seat.expires }));
    });
  }),
};
win.PublicKeyCredential = function () {};
vm.createContext(box);
vm.runInContext(fs.readFileSync(input.script, "utf8"), box);
seat.sleep = (ms) => { now += ms; };
const settle = async () => { for (let i = 0; i < 30; i++) { await null; } };
// fire gives an event to its target as a browser does; a disabled control
// hears none.
async function fire(target, type, props) {
  const e = Object.assign({ type, prevented: false, preventDefault() { this.prevented = true; } }, props);
  inside = type;
  const at = (n, capture) => n.on.filter((l) => l.type === type && l.capture === capture).forEach((l) => l.f(e));
  if (target !== win) { at(doc, true); }
  if (target !== doc && !target.disabled) { at(target, false); }
  if (target !== win) { at(doc, false); }
  inside = null;
  await settle();
  return e;
}
async function wait(ms) {
  for (const end = now + ms; now < end;) {
    now = Math.min(end, now + 16);
    const due = later.filter((l) => l.at <= now);
    later = later.filter((l) => l.at > now);
    due.forEach((l) => l.f());
    await settle();
    const run = frames;
    frames = [];
    run.forEach((f) => f(now));
    await settle();
  }
}
const on = { pointerId: 1, isPrimary: true, button: 0, clientX: 150, clientY: 126, width: 40, height: 40, pressure: 0.5, pointerType: "touch" };
const down = (p) => fire(el.approve, "pointerdown", Object.assign({}, on, p));
const move = (p) => fire(el.approve, "pointermove", Object.assign({}, on, p));
const lift = (p) => fire(el.approve, "pointerup", Object.assign({}, on, p));
const click = (detail) => fire(el.approve, "click", { detail });
const key = (type, k, p) => fire(el.approve, type, Object.assign({ key: k, repeat: false }, p));
const box2 = { seat, el, doc, win, fire, wait, down, move, lift, click, key };
(async () => {
  await settle();
  await new (Object.getPrototypeOf(async function () {}).constructor)(...Object.keys(box2), input.steps)(...Object.values(box2));
  await settle();
  console.log(JSON.stringify({
    Says: (el["hold-note"] ? el["hold-note"].textContent : "") + el["decide-status"].textContent,
    Button: el.approve.dataset.hold || "", Gets: gets, Asks: asks, Sent: sent, Confirms: !el.confirm.hidden,
    Marked: doc.documentElement.dataset.sent === "yes",
  }));
})().catch((e) => { console.error(e); process.exit(1); });
`

// holdPage is what the page came to: the words it says, the state of the
// button, the events inside which the passkey was asked, the challenges asked,
// the challenges a decision was sent with, whether the confirmation is open, and
// whether the document has the mark of a decision that was sent.
type holdPage struct {
	Says, Button     string
	Gets, Asks, Sent []string
	Confirms, Marked bool
	// Refused says that the seat refused the decision sent, and the mark is gone.
	Refused bool `json:"-"`
	// Waits says that the phone still asks: the mark is there, and nothing is sent.
	Waits bool `json:"-"`
}

// TestSeatHoldScriptRuns runs the decide script under node (when node is
// installed; the text of the script is checked in internal/seatapp) through the
// ends a press can have. First those that approve nothing: no passkey is asked,
// nothing is sent, the page says so, and the challenge is not used again. Then
// the hold that approves, the key held, the plain tap and the activation without a
// press. Each case counts the challenges asked, the passkeys asked and the
// decisions sent.
func TestSeatHoldScriptRuns(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the script's text is checked in internal/seatapp only")
	}
	harness := filepath.Join(t.TempDir(), "harness.js")
	if err := os.WriteFile(harness, []byte(holdHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	const (
		early     = "Released too early. Nothing was sent. Hold longer, until the button says Release to approve, or tap it for two steps."
		off       = "You moved off the button. Nothing was sent."
		second    = "Another finger or key stopped the hold. Nothing was sent."
		away      = "The hold was interrupted. Nothing was sent."
		long      = "This was held for too long. Nothing was sent. Hold the button again, or tap it."
		button    = "The mouse button changed. Nothing was sent."
		mouse     = `const m = { pointerType: "mouse", buttons: 1 }; await down(m); await wait(900); `
		done      = "Sent.\nDone."
		goOn      = `await fire(el["confirm-go"], "click", { detail: 1 }); `
		rate      = `seat.answer = { error: "rate_limited", say: "Too many taps. Wait a minute, then try again." }; `
		old       = `seat.verdict = { error: "challenge_stale", say: "This took too long, or the card changed. Look at the card and tap again." }; `
		asking    = "Asking the desk for this decision's challenge."
		check     = "Check the card, then confirm with your passkey."
		held      = `await down(); await wait(900); `
		uv        = "pointerup required"
		notYet    = "Hold the button to approve, or tap it for two steps. Nothing is sent before your passkey check."
		cancelled = "Cancelled. Nothing was sent."
		cancelTap = "Cancelled. Nothing was sent. You can also tap the button to approve in two steps."
		tap       = `await down(); await wait(80); await lift(); await click(1); `
		moreTaps  = `for (let i = 0; i < 3; i++) { await down(); await wait(50); await lift(); await click(1); await key("keydown", " "); await key("keyup", " "); await wait(10); } `
		unasked   = "Your phone did not ask for your passkey. Nothing was sent. Check the card, then confirm with the button."
		stale     = "The card changed. Nothing was sent."
	)
	one, two, none := []string{"approve"}, []string{"approve", "approve"}, []string{}
	for _, tc := range []struct {
		name, steps string
		twoSteps    bool
		want        holdPage
	}{
		// Nothing is sent.
		{name: "released early", steps: `await down(); await wait(600); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: early, Asks: one}},
		{name: "released at 304 ms", steps: `await down(); await wait(304); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: early, Asks: one}},
		{name: "a key released at 600 ms", steps: `await key("keydown", "Enter"); await wait(600); await key("keyup", "Enter"); await wait(2000);`, want: holdPage{Says: early, Asks: one}},
		{name: "scrolled at 200 ms", steps: `await down(); await wait(200); await fire(el.approve, "pointercancel", { pointerId: 1 }); await wait(2000);`, want: holdPage{Says: away, Asks: none}},
		{name: "a hold of 250 ms has not asked", steps: `await down(); await wait(250);`, want: holdPage{Says: notYet, Button: "wait", Asks: none}},
		{name: "a hold of 350 ms has asked once", steps: `await down(); await wait(350);`, want: holdPage{Says: notYet, Button: "wait", Asks: one}},
		{name: "not released for 10 s", steps: `await down(); await wait(10700);`, want: holdPage{Says: notYet, Button: "ready", Asks: one}},
		{name: "never released", steps: `await down(); await wait(20000);`, want: holdPage{Says: long, Asks: one}},
		{name: "released after it was dropped", steps: `await down(); await wait(10900); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: long, Asks: one}},
		{name: "released late, with no frame since", steps: held + `seat.sleep(10000); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: long, Asks: one}},
		{name: "a key never released", steps: `await key("keydown", " "); await wait(10900); await key("keydown", " ", { repeat: true }); await wait(2000); await key("keyup", " ");`,
			want: holdPage{Says: long, Asks: one}},
		{name: "ready late, not released for 10 s", steps: `seat.delay = 5000; await down(); await wait(14900);`, want: holdPage{Says: notYet, Button: "ready", Asks: one}},
		{name: "ready late and never released", steps: `seat.delay = 5000; await down(); await wait(15700);`, want: holdPage{Says: long, Asks: one}},
		{name: "moved off", steps: held + `await move({ clientY: 200 }); await move({}); await lift(); await click(1);`, want: holdPage{Says: off, Asks: one}},
		{name: "released off the button", steps: held + `await lift({ clientX: 400 });`, want: holdPage{Says: off, Asks: one}},
		{name: "the page scrolled", steps: held + `await fire(doc, "scroll"); await lift();`, want: holdPage{Says: "The page moved. Nothing was sent.", Asks: one}},
		{name: "taken by the browser", steps: held + `await fire(el.approve, "pointercancel", { pointerId: 1 }); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "a second finger", steps: held + `await fire(doc, "pointerdown", { pointerId: 2, isPrimary: false, button: 0 }); await lift();`, want: holdPage{Says: second, Asks: one}},
		{name: "a second finger on the button", steps: held + `await down({ pointerId: 2, isPrimary: false }); await lift({ pointerId: 2 }); await lift();`, want: holdPage{Says: second, Asks: one}},
		// Of a mouse, exactly the main button is pressed all the time: a second
		// button is a move with other buttons, and one let go outside the page
		// comes back with none.
		{name: "a second mouse button", steps: mouse + `await move(Object.assign({}, m, { buttons: 3 })); await move(m); await lift(Object.assign({}, m, { buttons: 0 })); await click(1); await wait(2000);`,
			want: holdPage{Says: button, Asks: one}},
		{name: "a second mouse button at once", steps: `const m = { pointerType: "mouse", buttons: 1 }; await down(m); await wait(50); await move(Object.assign({}, m, { buttons: 5 })); await lift(Object.assign({}, m, { buttons: 0 })); await click(1); await wait(2000);`,
			want: holdPage{Says: button, Asks: none}},
		{name: "the mouse button was let go elsewhere", steps: mouse + `await move(Object.assign({}, m, { buttons: 0 })); await lift(Object.assign({}, m, { buttons: 0 }));`,
			want: holdPage{Says: button, Asks: one}},
		{name: "another mouse button alone", steps: `const m = { pointerType: "mouse", button: 2, buttons: 2 }; await down(m); await wait(900); await lift(Object.assign({}, m, { buttons: 0 }));`,
			want: holdPage{Says: notYet, Asks: none}},
		{name: "a key beside the finger", steps: held + `await fire(doc, "keydown", { key: "Tab" }); await lift();`, want: holdPage{Says: second, Asks: one}},
		{name: "the window lost the focus", steps: held + `await fire(win, "blur"); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "the page was left", steps: held + `await fire(win, "pagehide"); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "the page was hidden", steps: held + `doc.hidden = true; await fire(doc, "visibilitychange"); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "the card went stale", steps: held + `doc.documentElement.dataset.stale = "yes"; el.approve.disabled = true; await wait(20); await lift();`,
			want: holdPage{Says: "The card changed. Nothing was sent.", Asks: one}},
		{name: "stale at the release", steps: held + `doc.documentElement.dataset.stale = "yes"; await lift();`, want: holdPage{Says: "The card changed. Nothing was sent.", Asks: one}},
		{name: "a press on a stale page", steps: `doc.documentElement.dataset.stale = "yes"; ` + held + `await lift();`, want: holdPage{Says: notYet, Asks: none}},
		{name: "the challenge ran out", steps: `seat.expires = 5; await down(); await wait(6000); await lift();`, want: holdPage{Says: "This took too long. Nothing was sent. Hold the button again, or tap it.", Asks: one}},
		{name: "the card expired", steps: `seat.answer = { error: "card_expired", say: "The card's time ran out." }; ` + held + `await lift(); await click(1);`,
			want: holdPage{Says: "The card's time ran out. Nothing was sent.", Asks: one}},
		{name: "the session ended", steps: `seat.answer = { error: "session_ended", say: "The session ended. Log in again." }; ` + held + `await lift();`,
			want: holdPage{Says: "The session ended. Log in again. Nothing was sent.", Asks: one}},
		{name: "an earlier decision is open", steps: `seat.answer = { error: "sent_unknown", say: "Look first." }; ` + held + `await lift();`, want: holdPage{Says: "Look first.", Asks: one}},
		{name: "no answer", steps: `seat.answer = "network"; ` + held + `await lift();`, want: holdPage{Says: "The seat cannot be reached. Nothing was sent.", Asks: one}},
		{name: "another key", steps: `await key("keydown", " "); await wait(900); await key("keydown", "Escape"); await key("keyup", " ");`, want: holdPage{Says: second, Asks: one}},
		{name: "a key held off the button", steps: `await key("keydown", "Enter"); await wait(900); await fire(el.approve, "blur"); await fire(doc, "keyup", { key: "Enter" });`,
			want: holdPage{Says: away, Asks: one}},
		{name: "a repeat alone is no press", steps: `await key("keydown", " ", { repeat: true }); await wait(900); await key("keyup", " ");`, want: holdPage{Says: notYet, Asks: none}},

		// A hold without its challenge waits for it, and one that was dropped
		// is never used: its answer comes late, and the next press has its own.
		{name: "held without a challenge", steps: `seat.delay = 5000; await down(); await wait(3000);`, want: holdPage{Says: notYet, Button: "wait", Asks: one}},
		{name: "released without a challenge", steps: `seat.delay = 5000; await down(); await wait(3000); await lift(); await click(1); await wait(9000);`, want: holdPage{Says: early, Asks: one}},
		{name: "the challenge came late", steps: `seat.delay = 3000; await down(); await wait(3500); await lift();`, want: holdPage{Says: done, Gets: []string{uv}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "a dropped challenge", steps: held + `await fire(win, "blur"); await lift(); ` + held + `await lift();`,
			want: holdPage{Says: done, Gets: []string{uv}, Asks: []string{"approve", "approve"}, Sent: []string{"challenge 2"}}},
		{name: "a dropped question", steps: `seat.delay = 500; await down(); await wait(400); await lift(); await click(1); await down(); await wait(450); await fire(win, "pagehide"); await lift(); await down(); await wait(1500); await lift();`,
			want: holdPage{Says: done, Gets: []string{uv}, Asks: []string{"approve", "approve", "approve"}, Sent: []string{"challenge 3"}}},
		{name: "a late answer is not the next press's", steps: `seat.delay = 700; await down(); await wait(400); await lift(); await click(1); await down(); await wait(1000); await lift();`,
			want: holdPage{Says: early, Asks: []string{"approve", "approve"}}},
		{name: "one question at a time", steps: `seat.delay = 3000; await down(); await wait(400); await lift(); await click(1); seat.delay = 20; await down(); await wait(1000);`,
			want: holdPage{Says: early, Button: "wait", Asks: one}},
		{name: "deny after a hold", steps: held + `await lift({ clientX: 400 }); await fire(el.deny, "click", { detail: 1 }); await wait(100);`,
			want: holdPage{Says: check, Asks: []string{"approve", "deny"}, Confirms: true}},

		// Approved.
		{name: "held and released", steps: held + `await lift(); await click(1);`, want: holdPage{Says: done, Gets: []string{uv}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "the passkey was cancelled at 5 s", steps: `seat.refuse = 5000; ` + held + `await lift(); await click(1); await wait(6000);`, want: holdPage{Says: cancelTap, Gets: []string{uv}, Asks: one}},
		{name: "the passkey was cancelled at 750 ms", steps: `seat.refuse = 750; ` + held + `await lift(); await click(1); await wait(2000);`, want: holdPage{Says: cancelTap, Gets: []string{uv}, Asks: one}},
		{name: "again after a cancel", steps: `seat.refuse = 5000; ` + held + `await lift(); await wait(6000); seat.refuse = null; ` + held + `await lift();`,
			want: holdPage{Says: done, Gets: []string{uv, uv}, Asks: []string{"approve", "approve"}, Sent: []string{"challenge 2"}}},
		{name: "held with the mouse", steps: mouse + `await move(m); await lift(Object.assign({}, m, { buttons: 0 })); await click(1);`,
			want: holdPage{Says: done, Gets: []string{uv}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "space", steps: `await key("keydown", " "); for (let i = 0; i < 20; i++) { await wait(50); await key("keydown", " ", { repeat: true }); } await key("keyup", " ");`,
			want: holdPage{Says: done, Gets: []string{"keyup required"}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "enter", steps: `await key("keydown", "Enter"); await wait(900); await key("keyup", "Enter");`,
			want: holdPage{Says: done, Gets: []string{"keyup required"}, Asks: one, Sent: []string{"challenge 1"}}},

		// The phone refused before the owner can have answered: it may not take
		// the end of a long press for a gesture. The confirmation opens, whose
		// button is a plain tap, with a challenge of its own; and not on a card
		// that changed.
		{name: "the phone did not ask", steps: `seat.refuse = 100; ` + held + `await lift(); await click(1); await wait(1000);`,
			want: holdPage{Says: unasked, Gets: []string{uv}, Asks: two, Confirms: true}},
		{name: "the phone did not ask, 650 ms", steps: `seat.refuse = 650; ` + held + `await lift(); await click(1); await wait(1000);`,
			want: holdPage{Says: unasked, Gets: []string{uv}, Asks: two, Confirms: true}},
		{name: "the phone did not ask after a key", steps: `seat.refuse = 0; await key("keydown", " "); await wait(900); await key("keyup", " "); await wait(1000);`,
			want: holdPage{Says: unasked, Gets: []string{"keyup required"}, Asks: two, Confirms: true}},
		{name: "confirmed after the phone did not ask", steps: `seat.refuse = 100; ` + held + `await lift(); await click(1); await wait(1000); seat.refuse = null; await fire(el["confirm-go"], "click", { detail: 1 });`,
			want: holdPage{Says: done, Gets: []string{uv, "click required"}, Asks: two, Sent: []string{"challenge 2"}}},
		{name: "the confirmation's own button is refused", steps: `seat.refuse = 100; ` + held + `await lift(); await click(1); await wait(1000); await fire(el["confirm-go"], "click", { detail: 1 }); await wait(1000);`,
			want: holdPage{Says: cancelled, Gets: []string{uv, "click required"}, Asks: two}},
		{name: "a confirmation without a hold is refused", steps: `seat.refuse = 100; await click(0); await wait(1000); await fire(el["confirm-go"], "click", { detail: 0 }); await wait(1000);`,
			want: holdPage{Says: cancelled, Gets: []string{"click required"}, Asks: one}},
		{name: "stale when the phone did not ask", steps: `seat.refuse = 100; ` + held + `await lift(); doc.documentElement.dataset.stale = "yes"; await wait(1000);`,
			want: holdPage{Says: stale, Gets: []string{uv}, Asks: one}},
		{name: "stale before the new challenge", steps: `seat.refuse = 100; ` + held + `await lift(); seat.delay = 500; await wait(300); doc.documentElement.dataset.stale = "yes"; await wait(1000);`,
			want: holdPage{Says: stale, Gets: []string{uv}, Asks: two}},
		{name: "no new challenge", steps: `seat.refuse = 100; ` + held + `await lift(); seat.answer = { error: "desk_busy", say: "The desk is busy." }; await wait(1000);`,
			want: holdPage{Says: "The desk is busy. Nothing was sent.", Gets: []string{uv}, Asks: two}},
		{name: "the browser refused the site", steps: `seat.refuse = 0; seat.refusal = "SecurityError"; ` + held + `await lift(); await wait(1000);`,
			want: holdPage{Says: "The browser refused this site's name for a passkey. Nothing was sent.", Gets: []string{uv}, Asks: one}},
		{name: "another refusal at once", steps: `seat.refuse = 0; seat.refusal = "AbortError"; ` + held + `await lift(); await wait(1000);`,
			want: holdPage{Says: cancelTap, Gets: []string{uv}, Asks: one}},

		// A plain tap, of a finger or of a key, opens the confirmation, with one
		// challenge of its own, and its button decides. The browser's click after
		// it opens nothing more.
		{name: "a plain tap", steps: tap + `await wait(2000); if (doc.activeElement !== el["confirm-action"]) { throw new Error("the heading has no focus"); }`,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "released at 200 ms", steps: `await down(); await wait(200); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "released at 288 ms", steps: `await down(); await wait(288); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "a tap with the mouse", steps: `const m = { pointerType: "mouse", buttons: 1 }; await down(m); await wait(80); await move(m); await lift(Object.assign({}, m, { buttons: 0 })); await click(1); await wait(2000);`,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "a key pressed shortly", steps: `await key("keydown", " "); await wait(50); await key("keyup", " "); await wait(2000);`, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "enter pressed shortly", steps: `await key("keydown", "Enter"); await wait(50); await key("keyup", "Enter"); await wait(2000);`, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "a tap confirmed", steps: tap + `await wait(1000); ` + goOn, want: holdPage{Says: done, Gets: []string{"click required"}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "a key pressed shortly and confirmed", steps: `await key("keydown", " "); await wait(50); await key("keyup", " "); await wait(1000); ` + goOn,
			want: holdPage{Says: done, Gets: []string{"click required"}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "a tap after a dropped hold", steps: held + `await fire(win, "blur"); await lift(); await click(1); ` + tap + `await wait(1000); ` + goOn,
			want: holdPage{Says: done, Gets: []string{"click required"}, Asks: two, Sent: []string{"challenge 2"}}},
		{name: "a tap after a refused passkey", steps: `seat.refuse = 5000; ` + held + `await lift(); await click(1); await wait(6000); seat.refuse = null; ` + tap + `await wait(1000); ` + goOn,
			want: holdPage{Says: done, Gets: []string{uv, "click required"}, Asks: two, Sent: []string{"challenge 2"}}},
		{name: "a refusal after a tap", steps: `seat.refuse = 100; ` + tap + `await wait(1000); ` + goOn + `await wait(1000);`,
			want: holdPage{Says: cancelled, Gets: []string{"click required"}, Asks: one}},
		{name: "a tap cancelled, and again", steps: tap + `await wait(100); await fire(el["confirm-cancel"], "click", { detail: 1 }); ` + tap + `await wait(100);`,
			want: holdPage{Says: check, Asks: two, Confirms: true}},
		{name: "a hold after a tap was cancelled", steps: tap + `await wait(100); await fire(el["confirm-cancel"], "click", { detail: 1 }); ` + held + `await lift(); await click(1);`,
			want: holdPage{Says: done, Gets: []string{uv}, Asks: two, Sent: []string{"challenge 2"}}},

		// The click after a tap, however late, and further taps open nothing.
		{name: "a late click", steps: `await down(); await wait(80); await lift(); await wait(300); el.approve.disabled = false; await click(1); await click(0); await wait(100);`,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "a click after a tap was refused at once", steps: `seat.delay = 0; seat.answer = { error: "desk_busy", say: "The desk is busy." }; await down(); await wait(80); await lift(); await wait(16); seat.answer = null; await click(1); await wait(2000);`,
			want: holdPage{Says: "The desk is busy.", Asks: one}},
		{name: "a second quick tap on the same place", steps: tap + `await wait(100); ` + tap + goOn, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "taps while the challenge is asked", steps: `seat.delay = 1000; ` + tap + moreTaps, want: holdPage{Says: asking, Asks: one}},
		{name: "taps while a confirmation is open", steps: tap + `await wait(100); el.approve.disabled = false; ` + moreTaps, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "taps while the passkey is asked", steps: `seat.refuse = 60000; ` + held + `await lift(); await click(1); ` + moreTaps,
			want: holdPage{Says: "Waiting for your phone to ask for your face, finger or passcode.", Gets: []string{uv}, Asks: one, Waits: true}},
		{name: "a tap of a key while a finger holds", steps: held + `await key("keydown", " "); await wait(50); await key("keyup", " "); await lift(); await click(1); await wait(2000);`,
			want: holdPage{Says: second, Asks: one}},
		{name: "a tap of a finger while a key holds", steps: `await key("keydown", " "); await wait(900); ` + tap + `await key("keyup", " "); await wait(2000);`,
			want: holdPage{Says: second, Asks: one}},
		{name: "a click while a finger holds", steps: held + `await click(0); await wait(100);`, want: holdPage{Says: notYet, Button: "ready", Asks: one}},

		// A short press that was dropped is no tap.
		{name: "a tap moved off", steps: `await down(); await wait(50); await move({ clientY: 200 }); await move({}); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: off, Asks: none}},
		{name: "a tap let go off the button", steps: `await down(); await wait(50); await lift({ clientX: 400 }); await wait(2000);`, want: holdPage{Says: off, Asks: none}},
		{name: "a tap while the page scrolled", steps: `await down(); await wait(50); await fire(doc, "scroll"); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: "The page moved. Nothing was sent.", Asks: none}},
		{name: "a tap of two fingers", steps: `await down(); await wait(50); await down({ pointerId: 2, isPrimary: false }); await lift({ pointerId: 2, isPrimary: false }); await lift(); await click(1); await wait(2000);`,
			want: holdPage{Says: second, Asks: none}},
		{name: "a tap with another key", steps: `await key("keydown", " "); await wait(50); await key("keydown", "Enter"); await key("keyup", "Enter"); await key("keyup", " "); await wait(2000);`,
			want: holdPage{Says: second, Asks: none}},
		{name: "a tap while the page was hidden", steps: `await down(); await wait(50); doc.hidden = true; await fire(doc, "visibilitychange"); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: away, Asks: none}},
		{name: "a tap while the card went stale", steps: `await down(); await wait(50); doc.documentElement.dataset.stale = "yes"; await lift(); await click(1); await wait(2000);`, want: holdPage{Says: stale, Asks: none}},
		{name: "a tap on a stale page", steps: `doc.documentElement.dataset.stale = "yes"; ` + tap + `await wait(2000);`, want: holdPage{Says: notYet, Asks: none}},

		// A tap whose challenge is refused opens nothing, and the next tap asks again.
		{name: "a tap without an answer", steps: `seat.answer = "network"; ` + tap + `await wait(2000);`, want: holdPage{Says: "The seat cannot be reached. Nothing was sent.", Asks: one}},
		{name: "a tap refused, and again", steps: `seat.answer = { error: "desk_busy", say: "The desk is busy." }; ` + tap + `await wait(100); seat.answer = null; ` + tap + `await wait(100);`,
			want: holdPage{Says: check, Asks: two, Confirms: true}},
		{name: "a tap in an ended session", steps: `seat.answer = { error: "session_ended", say: "The session ended. Log in again." }; ` + tap + `await wait(100); el.approve.disabled = false; ` + tap + `await wait(100);`,
			want: holdPage{Says: "The session ended. Log in again.", Asks: one}},

		// The words of a refusal fit what the page asks for: a hold, a tap or Deny.
		// A page of two steps keeps the seat's.
		{name: "too many holds", steps: rate + held + `await lift();`, want: holdPage{Says: "Too many tries. Wait a minute, then try again. Nothing was sent.", Asks: one}},
		{name: "too many taps", steps: rate + tap + `await wait(100);`, want: holdPage{Says: "Too many tries. Wait a minute, then try again.", Asks: one}},
		{name: "too many taps on Deny", steps: rate + `await fire(el.deny, "click", { detail: 1 }); await wait(100);`, want: holdPage{Says: "Too many tries. Wait a minute, then try again.", Asks: []string{"deny"}}},
		{name: "too many taps on a page of two steps", twoSteps: true, steps: rate + `await click(1); await wait(100);`, want: holdPage{Says: "Too many taps. Wait a minute, then try again.", Asks: one}},
		{name: "a hold whose challenge was too old", steps: `seat.answer = { error: "challenge_expired", say: "This took too long. Tap again." }; ` + held + `await lift();`,
			want: holdPage{Says: "This took too long. Try again. Nothing was sent.", Asks: one}},
		{name: "a confirmation left too long", steps: `seat.expires = 5; ` + tap + `await wait(6000); ` + goOn, want: holdPage{Says: "This took too long. Try again.", Asks: one}},
		{name: "a confirmation left too long on a page of two steps", twoSteps: true, steps: `seat.expires = 5; await click(1); await wait(6000); ` + goOn,
			want: holdPage{Says: "This took too long. Tap again.", Asks: one}},
		{name: "a decision that came too late", steps: old + held + `await lift();`,
			want: holdPage{Says: "This took too long, or the card changed. Look at the card, then try again.", Gets: []string{uv}, Asks: one, Sent: []string{"challenge 1"}, Refused: true}},
		{name: "a decision that came too late on a page of two steps", twoSteps: true, steps: old + `await click(1); await wait(1000); ` + goOn,
			want: holdPage{Says: "This took too long, or the card changed. Look at the card and tap again.", Gets: []string{"click required"}, Asks: one, Sent: []string{"challenge 1"}, Refused: true}},

		// A click without a press opens the confirmation, whose button decides.
		{name: "an activation", steps: `await click(0); await wait(100);`, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "an activation with a made-up press", steps: `await down({ width: 0, height: 0 }); await lift(); await click(1); await wait(100);`,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "an activation after a finger", steps: held + `await lift({ clientX: 400 }); await click(0); await wait(100);`,
			want: holdPage{Says: check, Asks: []string{"approve", "approve"}, Confirms: true}},
		{name: "an activation with a click of its own, after a tap", steps: tap + `await wait(100); await fire(el["confirm-cancel"], "click", { detail: 1 }); await wait(500); await click(1); await wait(100);`,
			want: holdPage{Says: check, Asks: two, Confirms: true}},
		{name: "an activation confirmed", steps: `await click(0); await wait(1000); await fire(el["confirm-go"], "click", { detail: 0 });`,
			want: holdPage{Says: done, Gets: []string{"click required"}, Asks: one, Sent: []string{"challenge 1"}}},

		// The confirm button takes no click right after it appears, on every page
		// and for both actions: a second quick tap was not made for it. The
		// confirmation stays, and a later tap decides.
		{name: "a second quick tap", twoSteps: true, steps: `await click(1); await wait(100); ` + goOn,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "a second quick tap on Deny", twoSteps: true, steps: `await fire(el.deny, "click", { detail: 1 }); await wait(100); ` + goOn,
			want: holdPage{Says: check, Asks: []string{"deny"}, Confirms: true}},
		{name: "a second tap at 650 ms", twoSteps: true, steps: `await click(1); await wait(32); await wait(640); ` + goOn,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "a second tap at 750 ms", twoSteps: true, steps: `await click(1); await wait(32); await wait(752); ` + goOn,
			want: holdPage{Says: done, Gets: []string{"click required"}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "a slow answer and a second quick tap", twoSteps: true, steps: `seat.delay = 2000; await click(1); await wait(2100); ` + goOn + `await wait(1000); ` + goOn,
			want: holdPage{Says: done, Gets: []string{"click required"}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "a page of two steps", twoSteps: true, steps: held + `await lift(); await click(1); await wait(100);`,
			want: holdPage{Says: check, Asks: one, Confirms: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, err := json.Marshal(map[string]any{"script": filepath.Join(root(t), seatappDecideJS), "steps": tc.steps, "hold": !tc.twoSteps})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(node, harness)
			cmd.Stdin = bytes.NewReader(in)
			var out, errb bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errb
			if err := cmd.Run(); err != nil {
				t.Fatalf("node: %v: %s", err, errb.String())
			}
			var got holdPage
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("%v: %q", err, out.String())
			}
			want := tc.want
			if want.Button == "" && !tc.twoSteps {
				want.Button = "idle"
			}
			want.Marked = len(want.Sent) > 0 && !want.Refused || want.Waits
			if got.Marked != want.Marked || got.Says != want.Says || got.Button != want.Button || got.Confirms != want.Confirms ||
				!slices.Equal(got.Gets, want.Gets) || !slices.Equal(got.Asks, want.Asks) || !slices.Equal(got.Sent, want.Sent) {
				t.Errorf("the page came to\n%+v, want\n%+v", got, want)
			}
		})
	}
}
