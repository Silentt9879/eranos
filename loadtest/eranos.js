// Eranos's load test, for k6 (https://grafana.com/docs/k6/): phones with a
// group's page open, doing what the app does.
//
// Each virtual user is a phone. It opens a group's page, which reads the
// group, its expenses, its payments and the balances, and opens the
// group's WebSocket. Then, every few seconds, it adds an expense, records
// a payment, changes an expense, or just looks. After its own save it
// reads the page again, and so does every phone on the group when the news
// of a change reaches it. After a while the phone closes the page, and the
// virtual user opens another.
//
// Run it with Compose, against the API there:
//   docker compose run --rm k6
// or with k6 installed, against a server on this computer:
//   k6 run loadtest/eranos.js
//
// Settings, with -e NAME=value (or docker compose run -e NAME=value):
//   BASE_URL  the server, http://127.0.0.1:8080 unless set
//   PHONES    phones at the busiest, 300 unless set
//   GROUPS    groups they share, one for every 3 phones unless set
//   THINK     seconds a phone waits between actions, at most; 15 unless set
//   RAMP      how long to reach PHONES, 1m unless set
//   HOLD      how long to stay there, 3m unless set
//
// It adds groups, expenses and payments to the server it runs against.
import http from "k6/http";
import { check } from "k6";
import exec from "k6/execution";
import { Counter, Trend } from "k6/metrics";
import { setTimeout, clearTimeout } from "k6/timers";
import { WebSocket } from "k6/websockets";

const BASE = __ENV.BASE_URL || "http://127.0.0.1:8080";
const PHONES = Number(__ENV.PHONES || 300);
const GROUPS = Number(__ENV.GROUPS || Math.ceil(PHONES / 3));
const THINK = Number(__ENV.THINK || 15);

export const options = {
  setupTimeout: "5m",
  scenarios: {
    phones: {
      executor: "ramping-vus",
      stages: [
        { duration: __ENV.RAMP || "1m", target: PHONES },
        { duration: __ENV.HOLD || "3m", target: PHONES },
        { duration: "20s", target: 0 },
      ],
      // A phone stays on its page until it's done: at most 90 seconds.
      gracefulRampDown: "2m",
      gracefulStop: "2m",
    },
  },
  // What a person on a phone would notice. The test fails if any is missed.
  thresholds: {
    http_req_failed: ["rate<0.01"],
    "http_req_duration{kind:read}": ["p(95)<200"],
    "http_req_duration{kind:save}": ["p(95)<500"],
    news_delay: ["p(95)<1000"],
    checks: ["rate>0.99"],
    sockets_failed: ["count<1"],
  },
  summaryTrendStats: ["avg", "med", "p(95)", "p(99)", "max"],
};

// How long from sending a save until the news of it reached the saver's
// own page: as long as it takes the change to show on the other phones.
// Another phone's news, arriving first, would shorten it; with three
// phones to a group, each saving every few seconds, that's rare.
const newsDelay = new Trend("news_delay", true);
const news = new Counter("news");
const conflicts = new Counter("conflicts");
const socketsFailed = new Counter("sockets_failed");

const json = { "Content-Type": "application/json" };
const names = ["Jay", "Ali", "Mei", "Siti"];
const random = (min, max) => min + Math.random() * (max - min);
const amount = () => (random(5, 300)).toFixed(2);

// Requests are named by their route, as the server's logs and metrics are:
// a group's ID is the secret in its link, and one name per group would
// make a series per group.
const route = (method, pattern, kind) => ({ tags: { name: `${method} ${pattern}`, kind } });

export function setup() {
  const groups = [];
  // In batches, so that a thousand groups take seconds, not minutes.
  for (let i = 0; i < GROUPS; i += 20) {
    const made = http.batch(
      Array.from({ length: Math.min(20, GROUPS - i) }, (_, j) => [
        "POST",
        `${BASE}/api/groups`,
        JSON.stringify({ name: `Load test house ${i + j + 1}`, members: names }),
        { headers: json, ...route("POST", "/api/groups", "setup") },
      ]),
    );
    for (const res of made) {
      if (res.status !== 201) {
        throw new Error(`making a group: ${res.status} ${res.body}`);
      }
      const g = res.json();
      groups.push({ id: g.id, members: g.members.map((m) => m.id) });
    }
  }
  return { groups };
}

export default function (data) {
  const vu = exec.vu.idInTest;
  const group = data.groups[(vu - 1) % data.groups.length];
  const me = group.members[vu % group.members.length];
  const path = `${BASE}/api/groups/${group.id}`;
  const closeAt = Date.now() + random(30, 90) * 1000;
  let savedAt = null;
  let rereading = null;
  let next = null;
  let closing = false;

  // The page: what the app reads when it opens, and again after a change.
  const read = () => {
    const res = http.batch([
      ["GET", path, null, { responseType: "none", ...route("GET", "/api/groups/{group}", "read") }],
      ["GET", `${path}/expenses`, null, { responseType: "none", ...route("GET", "/api/groups/{group}/expenses", "read") }],
      ["GET", `${path}/payments`, null, { responseType: "none", ...route("GET", "/api/groups/{group}/payments", "read") }],
      ["GET", `${path}/balances`, null, { responseType: "none", ...route("GET", "/api/groups/{group}/balances", "read") }],
    ]);
    check(res, { "the page reads": (rs) => rs.every((r) => r.status === 200) });
  };

  const save = (method, url, body, pattern, extra = {}) => {
    savedAt = Date.now();
    return http.request(method, url, JSON.stringify(body), {
      headers: { ...json, ...extra.headers },
      ...route(method, pattern, "save"),
      ...(extra.responseCallback && { responseCallback: extra.responseCallback }),
    });
  };

  const addExpense = () => {
    const res = save("POST", `${path}/expenses`, { description: "Groceries", amount: amount(), paidBy: me },
      "/api/groups/{group}/expenses", { headers: { "Idempotency-Key": crypto.randomUUID() } });
    check(res, { "an expense is added": (r) => r.status === 201 });
  };

  const pay = () => {
    const to = group.members[(group.members.indexOf(me) + 1) % group.members.length];
    const res = save("POST", `${path}/payments`, { from: me, to, amount: amount() },
      "/api/groups/{group}/payments", { headers: { "Idempotency-Key": crypto.randomUUID() } });
    check(res, { "a payment is recorded": (r) => r.status === 201 });
  };

  // Changes the newest expense, as it was read. Someone else may have
  // changed it since: the app then shows theirs, and that's a 412, not a
  // failure.
  const change = () => {
    const list = http.get(`${path}/expenses`, route("GET", "/api/groups/{group}/expenses", "read"));
    const expenses = list.status === 200 ? list.json() : [];
    if (expenses.length === 0) {
      return addExpense();
    }
    const e = expenses[expenses.length - 1];
    const res = save("PUT", `${path}/expenses/${e.id}`, { description: e.description, amount: amount(), paidBy: e.paidBy },
      "/api/groups/{group}/expenses/{expense}", {
        headers: { "If-Match": `"${e.version}"` },
        responseCallback: http.expectedStatuses(200, 412),
      });
    if (res.status === 412) {
      conflicts.add(1);
    }
    check(res, { "an expense is changed, or found changed": (r) => r.status === 200 || r.status === 412 });
  };

  const act = () => {
    if (Date.now() >= closeAt) {
      closing = true;
      ws.close();
      return;
    }
    const r = Math.random();
    if (r < 0.25) addExpense();
    else if (r < 0.3) pay();
    else if (r < 0.35) change();
    if (r < 0.35) {
      // The app reads the page again after its own save. A virtual user
      // does one thing at a time, so this waits a moment, for the news of
      // the save to be timed as it comes, not after the reading.
      setTimeout(read, 50);
    }
    next = setTimeout(act, random(THINK / 3, THINK) * 1000);
  };

  const ws = new WebSocket(`${BASE.replace(/^http/, "ws")}/api/groups/${group.id}/live`);
  ws.onopen = () => {
    // The app reads the page each time it connects.
    read();
    next = setTimeout(act, random(1, THINK) * 1000);
  };
  ws.onmessage = () => {
    news.add(1);
    if (savedAt !== null) {
      newsDelay.add(Date.now() - savedAt);
      savedAt = null;
    }
    // News that comes within 100 ms is read once.
    if (rereading === null) {
      rereading = setTimeout(() => {
        rereading = null;
        read();
      }, 100);
    }
  };
  // A socket that fails, or that the server closes, is counted once.
  let failed = false;
  const fail = () => {
    if (!closing && !failed) {
      failed = true;
      socketsFailed.add(1);
    }
  };
  ws.onerror = fail;
  ws.onclose = () => {
    fail();
    clearTimeout(next);
    clearTimeout(rereading);
  };
}
