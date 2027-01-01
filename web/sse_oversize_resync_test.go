package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSEOversizeResyncFrontendNoLoop(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not in PATH; skipping frontend SSE resync test")
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const appJS = fs.readFileSync(process.argv[1], "utf8");
const start = appJS.indexOf("  let _sharedSseInstSeq");
const end = appJS.indexOf("  // A finished agent", appJS.indexOf("  function ensureSSEWatchdog"));
assert.ok(start >= 0 && end > start, "missing shared SSE slice anchors in app.js");
const sliceSrc = appJS.slice(start, end);

function makeCluster() {
  let now = 100000;
  let seq = 0;
  const timers = new Map();
  const storage = new Map();
  const channels = new Set();
  const esAll = [];
  let lockChain = Promise.resolve();
  let throwNextBC = false;

  const later = (fn, ms, repeat = false) => {
    const id = ++seq;
    timers.set(id, { fn, at: now + Math.max(0, Number(ms) || 0), repeat: repeat ? Math.max(1, Number(ms) || 1) : 0 });
    return id;
  };
  async function flushMicro(n = 12) {
    for (let i = 0; i < n; i++) await Promise.resolve();
  }
  async function advance(ms) {
    const endAt = now + ms;
    for (;;) {
      await flushMicro(6);
      const next = [...timers.entries()].sort((a, b) => a[1].at - b[1].at)[0];
      if (!next || next[1].at > endAt) break;
      const [id, task] = next;
      now = task.at;
      if (task.repeat) task.at += task.repeat;
      else timers.delete(id);
      task.fn();
    }
    now = endAt;
    await flushMicro(6);
  }

  class FakeBC {
    constructor(name) { this.name = name; this.onmessage = null; channels.add(this); }
    postMessage(msg) {
      if (throwNextBC && msg.t === "ev" && msg.ev === "super") {
        throwNextBC = false;
        throw new Error("DataCloneError: payload too large");
      }
      const cloned = structuredClone(msg);
      for (const peer of channels) {
        if (peer !== this && peer.name === this.name) {
          queueMicrotask(() => peer.onmessage?.({ data: structuredClone(cloned) }));
        }
      }
    }
    close() { this.onmessage = null; channels.delete(this); }
  }

  class FakeES {
    static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = 0;
      this.closed = false;
      this.listeners = new Map();
      esAll.push(this);
      queueMicrotask(() => { if (!this.closed) { this.readyState = 1; this.onopen?.({ type: "open" }); } });
    }
    addEventListener(k, fn) {
      if (!this.listeners.has(k)) this.listeners.set(k, new Set());
      this.listeners.get(k).add(fn);
    }
    removeEventListener(k, fn) { this.listeners.get(k)?.delete(fn); }
    emit(k, data, lastEventId = "") {
      if (this.closed) return;
      const set = this.listeners.get(k);
      if (!set) return;
      for (const fn of [...set]) fn({ type: k, data: String(data), lastEventId: String(lastEventId) });
    }
    close() { this.closed = true; this.readyState = 2; }
  }

  const locks = {
    request(_name, opts, acquire) {
      const p = lockChain.then(() => (opts?.signal?.aborted ? undefined : acquire()));
      lockChain = p.catch(() => {});
      return p;
    },
  };

  function spawnTab(apiImpl, hidden = false) {
    const docListeners = new Map();
    const winListeners = new Map();
    const dot = { className: "" };
    const etagMap = new Map();
    const addL = (m) => (k, fn) => {
      if (!m.has(k)) m.set(k, new Set());
      m.get(k).add(fn);
    };
    const fire = (m, k, ev = {}) => { for (const fn of [...(m.get(k) || [])]) fn(ev); };
    const ctx = {
      Date: { now: () => now },
      Math, JSON, Set, Map, Promise, Error, Number, String, Boolean, Array, Object, TextEncoder,
      AbortController, queueMicrotask, EventSource: FakeES, BroadcastChannel: FakeBC,
      navigator: { locks, standalone: false }, isSecureContext: true,
      localStorage: { getItem: k => storage.get(k) ?? null, setItem: (k, v) => storage.set(k, v), removeItem: k => storage.delete(k) },
      setTimeout: later, clearTimeout: id => timers.delete(id),
      setInterval: (fn, ms) => later(fn, ms, true), clearInterval: id => timers.delete(id),
      document: { hidden, addEventListener: addL(docListeners), removeEventListener() {} },
      addEventListener: addL(winListeners),
      $: (k) => (k === "#login" ? { hidden: true } : dot),
      cancelLists() {}, loadExternal() {}, loadHistory() {}, retryBrokenThumbs() {}, dismissHubOfflineToast() {},
      api: (path, opts = {}) => apiImpl(path, opts, etagMap),
      normSup: v => v, setLocalState(v) { ctx.localState = v; }, mergedState: () => ctx.localState,
      notifyTransitions() {}, scheduleSuperRender() {},
      view: null, state: {}, localState: {}, sup: { entries: [] },
    };
    ctx.window = ctx;
    vm.runInNewContext(sliceSrc + "\nwindow.__h = { connect, createSharedEventSource, getSup: () => sup, getState: () => localState, getEv: () => liveEv, getResyncState: () => resyncState, getEtags: () => liveSnapshotEtags };", ctx);
    return { ctx, h: ctx.__h, fireDoc: (k, ev) => fire(docListeners, k, ev), fireWin: (k, ev) => fire(winListeners, k, ev), setHidden: (v) => { ctx.document.hidden = v; } };
  }

  return { esAll, flushMicro, advance, spawnTab, armThrowBC: () => { throwNextBC = true; } };
}

(async () => {
  const c = makeCluster();
  let superCalls = 0, super304s = 0, stateCalls = 0, state304s = 0;
  let failSuper = false;
  let superEtag = '"true-big1"';
  let stateEtag = '"state-big1"';
  let superText = "recovered-super";
  let stateVal = 1;
  const seenIfNoneMatch = [];

  const apiImpl = async (path, opts, etagMap) => {
    const key = String(path);
    const cached = etagMap.get(key);
    if (key.startsWith("/api/super")) {
      superCalls++;
      if (failSuper) throw new Error("transient 503");
      if (cached && cached.etag === superEtag) {
        super304s++;
        seenIfNoneMatch.push(cached.etag);
        opts.onResponse?.({ status: 304, headers: { get: (h) => h.toLowerCase() === "etag" ? "W/" + superEtag : null } });
        return cached.data;
      }
      const data = { entries: [{ id: "e1", text: superText }] };
      etagMap.set(key, { etag: superEtag, data });
      opts.onResponse?.({ status: 200, headers: { get: (h) => h.toLowerCase() === "etag" ? "W/" + superEtag : null } });
      return data;
    }
    if (key === "/api/state") {
      stateCalls++;
      if (cached && cached.etag === stateEtag) {
        state304s++;
        opts.onResponse?.({ status: 304, headers: { get: (h) => h.toLowerCase() === "etag" ? stateEtag : null } });
        return cached.data;
      }
      const data = { ok: true, seq: stateVal };
      etagMap.set(key, { etag: stateEtag, data });
      opts.onResponse?.({ status: 200, headers: { get: (h) => h.toLowerCase() === "etag" ? stateEtag : null } });
      return data;
    }
    return { ok: true };
  };

  const leader = c.spawnTab(apiImpl, false);
  const follower = c.spawnTab(apiImpl, false);
  const hidden = c.spawnTab(apiImpl, true);
  for (const tab of [leader, follower, hidden]) tab.h.connect();
  await c.advance(50);

  assert.equal(c.esAll.length, 1, "3 tabs must share 1 native EventSource");
  const es = c.esAll[0];

  // Advance past initial adoptLeader sync debounce and reset counters before testing oversize resync.
  await c.advance(2000);
  superCalls = 0; super304s = 0; stateCalls = 0; state304s = 0; seenIfNoneMatch.length = 0;
  superEtag = '"true-big-2"';
  superText = "recovered-super";
  stateEtag = '"state-big-1b"';

  // 1. Oversize super resync triggers REST refresh only on visible tabs, keeps EventSource open.
  es.emit("resync", JSON.stringify({ event: "super", reason: "frame_too_large", bytes: 900000, limit: 524288, etag: superEtag }), superEtag);
  await c.advance(20);
  assert.equal(c.esAll.length, 1, "resync must never reconnect EventSource");
  assert.equal(es.closed, false, "leader EventSource stays open");
  assert.equal(superCalls, 2, "only visible leader + visible follower fetch super");
  assert.equal(leader.h.getSup().entries[0].text, "recovered-super");
  assert.equal(follower.h.getSup().entries[0].text, "recovered-super");
  assert.equal(hidden.h.getResyncState().super.deferredHidden, true, "hidden tab defers resync");

  // 2. Duplicate resync with same ETag (even weak/strong normalized) short-circuits.
  es.emit("resync", JSON.stringify({ event: "super", reason: "frame_too_large", etag: "W/" + superEtag }), "W/" + superEtag);
  await c.advance(2000);
  assert.equal(superCalls, 2, "duplicate ETag resync must short-circuit");

  // 3. Returning hidden tab visible flushes deferred resync without reconnecting EventSource.
  hidden.setHidden(false);
  hidden.fireDoc("visibilitychange");
  await c.advance(20);
  assert.equal(superCalls, 3, "hidden tab flushes deferred super resync on visibility restore");
  assert.equal(hidden.h.getResyncState().super.deferredHidden, false);
  assert.equal(c.esAll.length, 1, "flushing deferred resync must not reconnect");

  // 4. State resync + ETag/304 reuse (all 3 tabs are now visible).
  es.emit("resync", JSON.stringify({ event: "state", reason: "frame_too_large", etag: stateEtag }), stateEtag);
  await c.advance(20);
  assert.equal(stateCalls, 3, "all 3 now-visible tabs fetch /api/state");
  stateEtag = '"state-big2"';
  stateVal = 2;
  es.emit("resync", JSON.stringify({ event: "state", reason: "frame_too_large", etag: stateEtag }), stateEtag);
  await c.advance(1200);
  assert.equal(stateCalls, 6, "new state ETag refreshes all 3 tabs after debounce");
  assert.equal(leader.h.getState().seq, 2);

  // 5. Burst of resyncs during transient REST failure coalesces & backs off with zero reconnects.
  failSuper = true;
  const beforeFail = superCalls;
  for (let i = 0; i < 6; i++) {
    es.emit("resync", JSON.stringify({ event: "super", reason: "frame_too_large", etag: '"fail-' + i + '"' }), '"fail-' + i + '"');
    await c.advance(50);
  }
  const failDelta = superCalls - beforeFail;
  assert.ok(failDelta <= 4, "failure burst must coalesce/backoff, got " + failDelta + " calls");
  assert.equal(c.esAll.length, 1, "REST failures must never trigger reconnect loop");

  // Recover and confirm ETag/304 path works when server serves matching cached ETag.
  failSuper = false;
  superEtag = '"true-big-2"';
  leader.h.getEtags().super = ""; // force wire check through api etag cache
  await c.advance(4000);
  es.emit("resync", JSON.stringify({ event: "super", reason: "frame_too_large", etag: '"true-unknown"' }), '"true-unknown"');
  await c.advance(2000);
  assert.ok(super304s >= 1 && seenIfNoneMatch.includes('"true-big-2"'), "expected ETag/304 reuse during resync");

  // 6. BroadcastChannel oversize fan-out & postMessage throw both downgrade to resync for Follower while Leader keeps full local event.
  for (const tab of [leader, follower, hidden]) tab.h.getEv().close();
  const c2 = makeCluster();
  const tL = c2.spawnTab(apiImpl, false);
  const tF = c2.spawnTab(apiImpl, false);
  let bcNeedResyncs = 0;
  const bcLeader = tL.h.createSharedEventSource("/api/events?workers=index", () => { bcNeedResyncs++; }, { maxBroadcastBytes: 64 });
  const leaderEvents = [];
  const followerEvents = [];
  bcLeader.addEventListener("super", (e) => leaderEvents.push({ type: "super", data: e.data }));
  await c2.advance(50);
  const bcFollower = tF.h.createSharedEventSource("/api/events?workers=index", () => { bcNeedResyncs++; }, { maxBroadcastBytes: 64 });
  bcFollower.addEventListener("super", (e) => followerEvents.push({ type: "super", data: e.data }));
  bcFollower.addEventListener("resync", (e) => followerEvents.push({ type: "resync", data: JSON.parse(e.data), id: e.lastEventId }));
  await c2.advance(50);
  assert.equal(bcLeader.isLeader, true, "tL must hold leadership in isolated cluster");
  assert.equal(c2.esAll.length, 1, "isolated cluster must share 1 native EventSource");
  bcNeedResyncs = 0;
  const bcES = c2.esAll[0];
  const big = JSON.stringify({ pad: "x".repeat(200) });
  bcES.emit("super", big, '"bc-big-1"');
  await c2.advance(10);
  assert.equal(leaderEvents.length, 1, "Leader keeps full local event");
  assert.equal(leaderEvents[0].data, big);
  assert.equal(followerEvents.length, 1);
  assert.equal(followerEvents[0].type, "resync", "oversize BC frame downgrades to resync");
  assert.equal(followerEvents[0].data.reason, "frame_too_large");
  assert.equal(followerEvents[0].data.event, "super");
  assert.equal(followerEvents[0].id, '"bc-big-1"');

  c2.armThrowBC();
  bcES.emit("super", '{"ok":1}', '"bc-err-1"');
  await c2.advance(10);
  assert.equal(leaderEvents.length, 2, "Leader keeps full local event even when BC postMessage throws");
  assert.equal(followerEvents.length, 2);
  assert.equal(followerEvents[1].type, "resync", "BC postMessage error downgrades to resync");
  assert.equal(followerEvents[1].data.reason, "broadcast_error");
  assert.equal(followerEvents[1].id, '"bc-err-1"');
  assert.equal(bcNeedResyncs, 0, "downgraded resync must keep seq continuity without firing onNeedResync");

  bcLeader.close();
  bcFollower.close();
  assert.equal(state304s, 0);
  process.stdout.write("SSE_OVERSIZE_RESYNC_OK\n");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	cmd := exec.Command(node, "-e", script, appJSPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("frontend SSE oversize resync test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "SSE_OVERSIZE_RESYNC_OK") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
