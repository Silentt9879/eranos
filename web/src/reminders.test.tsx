import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import sw from "../public/sw.js?raw";
import { timing, type Group } from "./api";
import { FakeSocket } from "./fakeSocket";
import { GroupPage } from "./GroupPage";
import { liveTiming } from "./live";
import { fromBase64url, remindingAs } from "./reminders";

const group: Group = {
  id: "G1",
  name: "Sri Petaling house",
  members: [
    { id: "JAY", name: "Jay" },
    { id: "MEI", name: "Mei" },
  ],
  createdAt: "2026-12-01T00:00:00Z",
};

// The server's key: 65 bytes, a P-256 point, in base64url.
const serverKey = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4";
const reminders = "/api/groups/G1/members/JAY/reminders";

let answers: Record<string, () => Response>;
let fetchMock: ReturnType<typeof vi.fn>;

function json(status: number, body: unknown) {
  return () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

/** A browser's push subscription, made for a key. */
class FakeSubscription {
  readonly options: { userVisibleOnly: boolean; applicationServerKey: ArrayBuffer };
  constructor(
    readonly endpoint: string,
    key: Uint8Array,
  ) {
    this.options = { userVisibleOnly: true, applicationServerKey: key.slice().buffer };
  }
  toJSON() {
    return { endpoint: this.endpoint, expirationTime: null, keys: { p256dh: "P256DH", auth: "AUTH" } };
  }
  unsubscribe = vi.fn(async () => {
    browser.push.current = null;
    return true;
  });
}

/** The browser's push and notification APIs, as far as the app uses them. */
const browser = {
  push: {
    current: null as FakeSubscription | null,
    made: 0,
    getSubscription: vi.fn(async () => browser.push.current),
    subscribe: vi.fn(async (o: { userVisibleOnly: boolean; applicationServerKey: Uint8Array }) => {
      browser.push.made++;
      browser.push.current = new FakeSubscription(`https://fcm.googleapis.com/fcm/send/${browser.push.made}`, o.applicationServerKey);
      return browser.push.current;
    }),
  },
  registered: false,
  permission: "default" as NotificationPermission,
  answer: "granted" as NotificationPermission,
};

function install() {
  const registration = { pushManager: browser.push };
  Object.defineProperty(navigator, "serviceWorker", {
    configurable: true,
    value: {
      register: vi.fn(async () => {
        browser.registered = true;
        return registration;
      }),
      ready: Promise.resolve(registration),
      getRegistration: vi.fn(async () => (browser.registered ? registration : undefined)),
    },
  });
  vi.stubGlobal("PushManager", function PushManager() {});
  vi.stubGlobal("Notification", {
    get permission() {
      return browser.permission;
    },
    requestPermission: vi.fn(async () => {
      browser.permission = browser.answer;
      return browser.answer;
    }),
  });
}

function uninstall() {
  Reflect.deleteProperty(navigator, "serviceWorker");
  vi.stubGlobal("PushManager", undefined);
  Reflect.deleteProperty(window, "PushManager");
  vi.stubGlobal("Notification", undefined);
  Reflect.deleteProperty(window, "Notification");
}

beforeEach(() => {
  timing.retryDelays = [0, 0];
  localStorage.clear();
  localStorage.setItem("eranos.groups", JSON.stringify([{ id: "G1", name: "Sri Petaling house", me: "JAY" }]));
  window.history.replaceState(null, "", "/");
  vi.stubGlobal("scrollTo", () => {});
  liveTiming.settle = 0;
  liveTiming.retryDelays = [0];
  FakeSocket.reset();
  vi.stubGlobal("WebSocket", FakeSocket);
  Object.defineProperty(window, "isSecureContext", { configurable: true, value: true });

  browser.push.current = null;
  browser.push.made = 0;
  browser.registered = false;
  browser.permission = "default";
  browser.answer = "granted";
  install();

  answers = {
    "GET /api/groups/G1": json(200, group),
    "GET /api/groups/G1/balances": json(200, {
      balances: [
        { member: "JAY", amount: "-50.00" },
        { member: "MEI", amount: "50.00" },
      ],
      settleUp: [{ from: "JAY", to: "MEI", amount: "50.00" }],
    }),
    "GET /api/groups/G1/expenses": json(200, []),
    "GET /api/groups/G1/payments": json(200, []),
    "GET /api/push/key": json(200, { key: serverKey }),
    [`PUT ${reminders}`]: () => new Response(null, { status: 204 }),
    [`DELETE ${reminders}`]: () => new Response(null, { status: 204 }),
  };
  fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
    const answer = answers[`${init?.method ?? "GET"} ${path}`];
    return answer ? answer() : json(404, { error: "not found" })();
  });
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  Reflect.deleteProperty(navigator, "serviceWorker");
  Reflect.deleteProperty(window, "isSecureContext");
});

function open() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <GroupPage id="G1" />
    </QueryClientProvider>,
  );
}

function sent(method: string, path = reminders) {
  return fetchMock.mock.calls
    .filter(([p, init]) => p === path && init?.method === method)
    .map(([, init]) => JSON.parse(init.body as string) as unknown);
}

const toggle = () => screen.findByRole("switch", { name: /remind me/i });

describe("reminders", () => {
  it("turn on, asking first, and off", async () => {
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    expect((sw as HTMLInputElement).checked).toBe(false);

    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(true));
    expect(Notification.requestPermission).toHaveBeenCalledTimes(1);
    expect(navigator.serviceWorker.register).toHaveBeenCalledWith("/sw.js");
    expect(browser.push.subscribe).toHaveBeenCalledTimes(1);
    const options = browser.push.subscribe.mock.calls[0]![0];
    expect(options.userVisibleOnly).toBe(true);
    expect(Array.from(options.applicationServerKey)).toEqual(Array.from(fromBase64url(serverKey)));
    expect(sent("PUT")).toEqual([
      { endpoint: "https://fcm.googleapis.com/fcm/send/1", expirationTime: null, keys: { p256dh: "P256DH", auth: "AUTH" } },
    ]);
    expect(remindingAs("G1")).toBe("JAY");

    const sub = browser.push.current!;
    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(false));
    expect(sent("DELETE")).toEqual([{ endpoint: "https://fcm.googleapis.com/fcm/send/1" }]);
    expect(remindingAs("G1")).toBeUndefined();
    // No group reminds here now: the browser's subscription goes too.
    expect(sub.unsubscribe).toHaveBeenCalled();
  });

  it("keep the browser's subscription while another group uses it", async () => {
    localStorage.setItem("eranos.reminders", JSON.stringify({ G2: "SAM" }));
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(true));
    const sub = browser.push.current!;
    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(false));
    expect(sub.unsubscribe).not.toHaveBeenCalled();
    expect(remindingAs("G2")).toBe("SAM");
  });

  it("aren't offered when the server sends none", async () => {
    delete answers["GET /api/push/key"];
    open();
    await screen.findByText("You owe RM50.00");
    await waitFor(() => expect(fetchMock.mock.calls.some(([p]) => p === "/api/push/key")).toBe(true));
    expect(screen.queryByRole("heading", { name: "Reminders" })).toBeNull();
  });

  it("say so when notifications are refused, or not allowed yet", async () => {
    browser.answer = "default";
    open();
    const user = userEvent.setup();
    await user.click(await toggle());
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "Allow notifications when your browser asks, to get reminders.");
    expect((screen.getByRole("switch") as HTMLInputElement).checked).toBe(false);

    browser.answer = "denied";
    await user.click(screen.getByRole("switch"));
    expect(await screen.findByText(/Notifications are blocked for Eranos/)).toBeTruthy();
    expect(screen.queryByRole("switch")).toBeNull();
    expect(sent("PUT")).toEqual([]);
    expect(browser.push.subscribe).not.toHaveBeenCalled();
  });

  it("say when the server refuses", async () => {
    answers[`PUT ${reminders}`] = json(400, { error: "that isn't a push service Eranos sends to" });
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    await user.click(sw);
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "That isn't a push service Eranos sends to.");
    expect((sw as HTMLInputElement).checked).toBe(false);
    expect(remindingAs("G1")).toBeUndefined();
  });

  it("say when the browser can't subscribe", async () => {
    browser.push.subscribe.mockRejectedValueOnce(new DOMException("push service error", "AbortError"));
    open();
    const user = userEvent.setup();
    await user.click(await toggle());
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "This browser couldn't sign up for reminders. Try again later.");
  });

  it("replace a subscription made for another key", async () => {
    browser.registered = true;
    const old = new FakeSubscription("https://fcm.googleapis.com/fcm/send/old", new Uint8Array(65));
    browser.push.current = old;
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(true));
    expect(old.unsubscribe).toHaveBeenCalled();
    expect(sent("PUT")).toEqual([expect.objectContaining({ endpoint: "https://fcm.googleapis.com/fcm/send/1" })]);
  });

  it("reuse the subscription there is, for the same key", async () => {
    browser.registered = true;
    browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/kept", fromBase64url(serverKey));
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(true));
    expect(browser.push.subscribe).not.toHaveBeenCalled();
    expect(sent("PUT")).toEqual([expect.objectContaining({ endpoint: "https://fcm.googleapis.com/fcm/send/kept" })]);
  });

  it("are told to the server again on opening, as the browser may have renewed them", async () => {
    localStorage.setItem("eranos.reminders", JSON.stringify({ G1: "JAY" }));
    browser.registered = true;
    browser.permission = "granted";
    browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/renewed", fromBase64url(serverKey));
    open();
    const sw = await toggle();
    expect((sw as HTMLInputElement).checked).toBe(true);
    await waitFor(() => expect(sent("PUT")).toEqual([expect.objectContaining({ endpoint: "https://fcm.googleapis.com/fcm/send/renewed" })]));
  });

  it("aren't told to the server on opening when they're off here", async () => {
    // On in another group, with the browser subscribed for it.
    localStorage.setItem("eranos.reminders", JSON.stringify({ G2: "SAM" }));
    browser.registered = true;
    browser.permission = "granted";
    browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/1", fromBase64url(serverKey));
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    await act(async () => {});
    expect((sw as HTMLInputElement).checked).toBe(false);
    expect(sent("PUT")).toEqual([]);
    // Nor is anything stopped when you say you're someone else.
    await user.click(screen.getByRole("button", { name: "Not Jay?" }));
    await screen.findByText(/who are you/i);
    expect(sent("DELETE")).toEqual([]);
  });

  it("reuse a subscription from a browser that doesn't say its key", async () => {
    browser.registered = true;
    const kept = new FakeSubscription("https://fcm.googleapis.com/fcm/send/kept", fromBase64url(serverKey));
    (kept.options as { applicationServerKey: ArrayBuffer | null }).applicationServerKey = null;
    browser.push.current = kept;
    open();
    const user = userEvent.setup();
    const sw = await toggle();
    await user.click(sw);
    await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(true));
    expect(browser.push.subscribe).not.toHaveBeenCalled();
  });

  for (const [why, set] of [
    ["the browser has dropped them", () => {}],
    ["notifications are to be asked again", () => {
      browser.permission = "default";
      browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/1", fromBase64url(serverKey));
    }],
    ["the server's key has changed", () => {
      browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/1", new Uint8Array(65));
    }],
  ] as const) {
    it(`are off on opening, once ${why}`, async () => {
      localStorage.setItem("eranos.reminders", JSON.stringify({ G1: "JAY" }));
      browser.registered = true;
      browser.permission = "granted";
      set();
      open();
      const sw = await toggle();
      await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(false));
      expect(remindingAs("G1")).toBeUndefined();
      expect(sent("PUT")).toEqual([]);
    });
  }

  it("are off on opening, once notifications are blocked", async () => {
    localStorage.setItem("eranos.reminders", JSON.stringify({ G1: "JAY" }));
    browser.registered = true;
    browser.permission = "denied";
    browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/1", fromBase64url(serverKey));
    open();
    expect(await screen.findByText(/Notifications are blocked for Eranos/)).toBeTruthy();
    expect(remindingAs("G1")).toBeUndefined();
  });

  it("stop when you say you're someone else", async () => {
    localStorage.setItem("eranos.reminders", JSON.stringify({ G1: "JAY" }));
    browser.registered = true;
    browser.permission = "granted";
    browser.push.current = new FakeSubscription("https://fcm.googleapis.com/fcm/send/1", fromBase64url(serverKey));
    open();
    const user = userEvent.setup();
    await toggle();
    await user.click(screen.getByRole("button", { name: "Not Jay?" }));
    await waitFor(() => expect(sent("DELETE")).toEqual([{ endpoint: "https://fcm.googleapis.com/fcm/send/1" }]));
    expect(remindingAs("G1")).toBeUndefined();
  });

  it("explain where they can't be had", async () => {
    const cases: [string, () => void, RegExp][] = [
      ["insecure", () => Object.defineProperty(window, "isSecureContext", { configurable: true, value: false }), /secure \(https\) link/],
      ["unsupported", uninstall, /This browser can't show reminders/],
      [
        "an iPhone's Safari",
        () => {
          uninstall();
          vi.spyOn(navigator, "userAgent", "get").mockReturnValue(
            "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1",
          );
        },
        /Add to Home Screen/,
      ],
      [
        "an iPhone too old for them, on the Home Screen",
        () => {
          uninstall();
          vi.spyOn(navigator, "userAgent", "get").mockReturnValue(
            "Mozilla/5.0 (iPhone; CPU iPhone OS 15_8 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148",
          );
          Object.defineProperty(navigator, "standalone", { configurable: true, value: true });
        },
        /This browser can't show reminders/,
      ],
      [
        "an iPad's Safari",
        () => {
          uninstall();
          vi.spyOn(navigator, "userAgent", "get").mockReturnValue(
            "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Safari/605.1.15",
          );
          Object.defineProperty(navigator, "maxTouchPoints", { configurable: true, value: 5 });
        },
        /Add to Home Screen/,
      ],
    ];
    for (const [name, set, says] of cases) {
      set();
      open();
      expect(await screen.findByText(says), name).toBeTruthy();
      expect(screen.queryByRole("switch"), name).toBeNull();
      cleanup();
      vi.restoreAllMocks();
      Reflect.deleteProperty(navigator, "maxTouchPoints");
      Reflect.deleteProperty(navigator, "standalone");
      Object.defineProperty(window, "isSecureContext", { configurable: true, value: true });
      install();
    }
  });
});

/** runWorker runs the service worker with a fake of what it's given. */
function runWorker() {
  const listeners: Record<string, (event: unknown) => void> = {};
  const self = {
    addEventListener: (type: string, f: (event: unknown) => void) => {
      listeners[type] = f;
    },
    registration: { showNotification: vi.fn(async () => {}) },
    location: { origin: "https://eranos.example" },
    clients: {
      windows: [] as { url: string; focus: ReturnType<typeof vi.fn> }[],
      matchAll: vi.fn(async () => self.clients.windows),
      openWindow: vi.fn(async () => null),
    },
  };
  new Function("self", sw)(self);
  const fire = async (type: string, event: object) => {
    let done: Promise<unknown> = Promise.resolve();
    listeners[type]!({ ...event, waitUntil: (p: Promise<unknown>) => (done = p) });
    await done;
  };
  return { self, fire };
}

const pushed = (data: unknown) => ({ data: { json: () => (typeof data === "string" ? JSON.parse(data) : data) } });

describe("the service worker", () => {
  it("shows a reminder, replacing an older one", async () => {
    const { self, fire } = runWorker();
    await fire("push", pushed({ title: "You owe Mei RM50.00", body: "In Sri Petaling house. Tap to settle up.", url: "/g/G1", tag: "eranos-x" }));
    expect(self.registration.showNotification).toHaveBeenCalledWith("You owe Mei RM50.00", {
      body: "In Sri Petaling house. Tap to settle up.",
      icon: "/icon-192.png",
      tag: "eranos-x",
      renotify: true,
      data: { url: "/g/G1" },
    });
  });

  it("shows something for any push, as browsers require", async () => {
    const { self, fire } = runWorker();
    await fire("push", pushed("not json {"));
    await fire("push", { data: null });
    await fire("push", pushed({ title: 5, url: "https://evil.example/" }));
    await fire("push", pushed("null"));
    await fire("push", pushed("5"));
    for (const [title, options] of self.registration.showNotification.mock.calls as unknown as [string, { data: unknown }][]) {
      expect(title).toBe("Eranos");
      expect(options.data).toEqual({ url: "/" });
    }
    expect(self.registration.showNotification).toHaveBeenCalledTimes(5);
  });

  it("opens the group when tapped, or brings it forward if it's open", async () => {
    const { self, fire } = runWorker();
    const close = vi.fn();
    await fire("notificationclick", { notification: { close, data: { url: "/g/G1" } } });
    expect(close).toHaveBeenCalled();
    expect(self.clients.openWindow).toHaveBeenCalledWith("https://eranos.example/g/G1");

    const focus = vi.fn();
    self.clients.windows = [
      { url: "https://eranos.example/", focus: vi.fn() },
      { url: "https://eranos.example/g/G1", focus },
    ];
    await fire("notificationclick", { notification: { close, data: { url: "/g/G1" } } });
    expect(focus).toHaveBeenCalled();
    expect(self.clients.openWindow).toHaveBeenCalledTimes(1);
  });

  it("opens nothing but this site", async () => {
    for (const url of ["//evil.example/g/G1", "https://evil.example/", "/\\evil.example", "javascript:alert(1)", 7]) {
      const { self, fire } = runWorker();
      await fire("notificationclick", { notification: { close: () => {}, data: { url } } });
      expect(self.clients.openWindow, String(url)).toHaveBeenCalledWith("https://eranos.example/");
    }
  });
});

// Keep act() quiet about the query that settles after a test ends.
afterEach(async () => {
  await act(async () => {});
});
