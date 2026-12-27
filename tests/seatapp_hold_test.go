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
const seat = { delay: 20, answer: null, passkey: true };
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
    return seat.passkey ? Promise.resolve({ rawId: b, response: { clientDataJSON: b, authenticatorData: b, signature: b } })
      : Promise.reject({ name: "NotAllowedError" });
  } } },
  fetch: (path, o) => new Promise((yes, no) => {
    const body = JSON.parse(o.body);
    if (path === "/api/decide") { sent.push(body.challenge_id); yes(answer(true, { line: "Done.", say: "Sent.", held: false })); return; }
    asks.push(body.action);
    const id = "challenge " + asks.length, given = seat.answer;
    after(seat.delay, () => {
      if (given === "network") { no(new Error("no answer")); return; }
      if (given) { yes(answer(false, given)); return; }
      yes(answer(true, { challenge_id: id, challenge: "AAAA", allow: ["AAAA"], action: body.action, expires_in: 60 }));
    });
  }),
};
win.PublicKeyCredential = function () {};
vm.createContext(box);
vm.runInContext(fs.readFileSync(input.script, "utf8"), box);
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
  }));
})().catch((e) => { console.error(e); process.exit(1); });
`

// holdPage is what the page came to: the words it says, the state of the
// button, the events inside which the passkey was asked, the challenges asked,
// the challenges a decision was sent with, and whether the confirmation is open.
type holdPage struct {
	Says, Button     string
	Gets, Asks, Sent []string
	Confirms         bool
}

// TestSeatHoldScriptRuns runs the decide script under node (when node is
// installed; the text of the script is checked in internal/seatapp) through the
// ends a hold can have. First those that approve nothing: no passkey is asked,
// nothing is sent, the page says so, and the challenge is not used again. Then
// the hold that approves, the key held, and the activation without a press.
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
		early     = "Released too early. Nothing was sent. Hold the button until it says Release to approve."
		tap       = "Hold the button to approve."
		off       = "You moved off the button. Nothing was sent."
		second    = "Another finger or key stopped the hold. Nothing was sent."
		away      = "The hold was interrupted. Nothing was sent."
		done      = "Sent.\nDone."
		check     = "Check the card, then confirm with your passkey."
		held      = `await down(); await wait(900); `
		uv        = "pointerup required"
		notYet    = "Hold the button to approve. Nothing is sent before your passkey check."
		cancelled = "Cancelled. Nothing was sent."
	)
	one, none := []string{"approve"}, []string{}
	for _, tc := range []struct {
		name, steps string
		twoSteps    bool
		want        holdPage
	}{
		// Nothing is sent.
		{name: "released early", steps: `await down(); await wait(600); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: early, Asks: one}},
		{name: "a plain tap", steps: `await down(); await wait(80); await lift(); await click(1); await wait(2000);`, want: holdPage{Says: tap, Asks: one}},
		{name: "never released", steps: `await down(); await wait(20000);`, want: holdPage{Says: notYet, Button: "ready", Asks: one}},
		{name: "moved off", steps: held + `await move({ clientY: 200 }); await move({}); await lift(); await click(1);`, want: holdPage{Says: off, Asks: one}},
		{name: "released off the button", steps: held + `await lift({ clientX: 400 });`, want: holdPage{Says: off, Asks: one}},
		{name: "the page scrolled", steps: held + `await fire(doc, "scroll"); await lift();`, want: holdPage{Says: "The page moved. Nothing was sent.", Asks: one}},
		{name: "taken by the browser", steps: held + `await fire(el.approve, "pointercancel", { pointerId: 1 }); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "a second finger", steps: held + `await fire(doc, "pointerdown", { pointerId: 2, isPrimary: false, button: 0 }); await lift();`, want: holdPage{Says: second, Asks: one}},
		{name: "a second finger on the button", steps: held + `await down({ pointerId: 2, isPrimary: false }); await lift({ pointerId: 2 }); await lift();`, want: holdPage{Says: second, Asks: one}},
		{name: "a key beside the finger", steps: held + `await fire(doc, "keydown", { key: "Tab" }); await lift();`, want: holdPage{Says: second, Asks: one}},
		{name: "the window lost the focus", steps: held + `await fire(win, "blur"); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "the page was left", steps: held + `await fire(win, "pagehide"); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "the page was hidden", steps: held + `doc.hidden = true; await fire(doc, "visibilitychange"); await lift();`, want: holdPage{Says: away, Asks: one}},
		{name: "the card went stale", steps: held + `doc.documentElement.dataset.stale = "yes"; el.approve.disabled = true; await wait(20); await lift();`,
			want: holdPage{Says: "The card changed. Nothing was sent.", Asks: one}},
		{name: "stale at the release", steps: held + `doc.documentElement.dataset.stale = "yes"; await lift();`, want: holdPage{Says: "The card changed. Nothing was sent.", Asks: one}},
		{name: "a press on a stale page", steps: `doc.documentElement.dataset.stale = "yes"; ` + held + `await lift();`, want: holdPage{Says: notYet, Asks: none}},
		{name: "the challenge ran out", steps: `await down(); await wait(61000); await lift();`, want: holdPage{Says: "This took too long. Nothing was sent. Hold the button again.", Asks: one}},
		{name: "the card expired", steps: `seat.answer = { error: "card_expired", say: "The card's time ran out." }; ` + held + `await lift(); await click(1);`,
			want: holdPage{Says: "The card's time ran out. Nothing was sent.", Asks: one}},
		{name: "the session ended", steps: `seat.answer = { error: "session_ended", say: "The session ended. Log in again." }; ` + held + `await lift();`,
			want: holdPage{Says: "The session ended. Log in again. Nothing was sent.", Asks: one}},
		{name: "an earlier decision is open", steps: `seat.answer = { error: "sent_unknown", say: "Look first." }; ` + held + `await lift();`, want: holdPage{Says: "Look first.", Asks: one}},
		{name: "no answer", steps: `seat.answer = "network"; ` + held + `await lift();`, want: holdPage{Says: "The seat cannot be reached. Nothing was sent.", Asks: one}},
		{name: "a key pressed shortly", steps: `await key("keydown", " "); await wait(50); await key("keyup", " "); await wait(2000);`, want: holdPage{Says: tap, Asks: one}},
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
		{name: "a dropped question", steps: `seat.delay = 500; await down(); await wait(100); await lift(); await click(1); await down(); await wait(450); await fire(win, "pagehide"); await lift(); await down(); await wait(1500); await lift();`,
			want: holdPage{Says: done, Gets: []string{uv}, Asks: []string{"approve", "approve", "approve"}, Sent: []string{"challenge 3"}}},
		{name: "a late answer is not the next press's", steps: `seat.delay = 700; await down(); await wait(100); await lift(); await click(1); await down(); await wait(1000); await lift();`,
			want: holdPage{Says: early, Asks: []string{"approve", "approve"}}},
		{name: "one question at a time", steps: `seat.delay = 3000; await down(); await wait(100); await lift(); await click(1); seat.delay = 20; await down(); await wait(1000);`,
			want: holdPage{Says: tap, Button: "wait", Asks: one}},
		{name: "deny after a hold", steps: held + `await lift({ clientX: 400 }); await fire(el.deny, "click", { detail: 1 }); await wait(100);`,
			want: holdPage{Says: check, Asks: []string{"approve", "deny"}, Confirms: true}},

		// Approved.
		{name: "held and released", steps: held + `await lift(); await click(1);`, want: holdPage{Says: done, Gets: []string{uv}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "the passkey was cancelled", steps: `seat.passkey = false; ` + held + `await lift(); await click(1);`, want: holdPage{Says: cancelled, Gets: []string{uv}, Asks: one}},
		{name: "again after a cancel", steps: `seat.passkey = false; ` + held + `await lift(); seat.passkey = true; ` + held + `await lift();`,
			want: holdPage{Says: done, Gets: []string{uv, uv}, Asks: []string{"approve", "approve"}, Sent: []string{"challenge 2"}}},
		{name: "space", steps: `await key("keydown", " "); for (let i = 0; i < 20; i++) { await wait(50); await key("keydown", " ", { repeat: true }); } await key("keyup", " ");`,
			want: holdPage{Says: done, Gets: []string{"keyup required"}, Asks: one, Sent: []string{"challenge 1"}}},
		{name: "enter", steps: `await key("keydown", "Enter"); await wait(900); await key("keyup", "Enter");`,
			want: holdPage{Says: done, Gets: []string{"keyup required"}, Asks: one, Sent: []string{"challenge 1"}}},

		// A click without a press opens the confirmation, whose button decides.
		{name: "an activation", steps: `await click(0); await wait(100);`, want: holdPage{Says: check, Asks: one, Confirms: true}},
		{name: "an activation with a made-up press", steps: `await down({ width: 0, height: 0 }); await lift(); await click(1); await wait(100);`,
			want: holdPage{Says: check, Asks: []string{"approve", "approve"}, Confirms: true}},
		{name: "an activation after a finger", steps: held + `await lift({ clientX: 400 }); await click(0); await wait(100);`,
			want: holdPage{Says: check, Asks: []string{"approve", "approve"}, Confirms: true}},
		{name: "an activation confirmed", steps: `await click(0); await wait(100); await fire(el["confirm-go"], "click", { detail: 0 });`,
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
			if got.Says != want.Says || got.Button != want.Button || got.Confirms != want.Confirms ||
				!slices.Equal(got.Gets, want.Gets) || !slices.Equal(got.Asks, want.Asks) || !slices.Equal(got.Sent, want.Sent) {
				t.Errorf("the page came to\n%+v, want\n%+v", got, want)
			}
		})
	}
}
