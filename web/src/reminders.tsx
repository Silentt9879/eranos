// Reminders: a notification on this device when you've owed money in a
// group for a week. The server's worker sends them through the browser's
// push service, and the service worker (public/sw.js) shows them.
//
// One push subscription serves every group this browser reminds you in.
// Which groups those are, and as whom, is kept here, in localStorage.

import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api, ApiError, OfflineError, say, type Group, type Member } from "./api";
import { Problem } from "./ui";

const KEY = "eranos.reminders";

function read(): Record<string, string> {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(KEY) ?? "{}");
    if (saved && typeof saved === "object" && !Array.isArray(saved)) {
      return Object.fromEntries(Object.entries(saved).filter(([, m]) => typeof m === "string"));
    }
  } catch {
    // Unreadable: as if reminding nobody.
  }
  return {};
}

function setReminding(group: string, member: string | null) {
  const on = read();
  if (member) {
    on[group] = member;
  } else {
    delete on[group];
  }
  try {
    localStorage.setItem(KEY, JSON.stringify(on));
  } catch {
    // Storage is full or turned off.
  }
}

/** remindingAs says whom this browser reminds in a group, if anyone. */
export function remindingAs(group: string): string | undefined {
  return read()[group];
}

/** Why reminders can't be turned on in this browser. */
export type Blocker = "insecure" | "install" | "unsupported" | "blocked";

export function blocker(): Blocker | undefined {
  // Browsers offer push only to pages from https, or from this computer.
  if (!window.isSecureContext) {
    return "insecure";
  }
  const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
  // An iPhone or iPad offers it only to apps added to the Home Screen.
  if (!supported && appleMobile() && !standalone()) {
    return "install";
  }
  if (!supported) {
    return "unsupported";
  }
  return Notification.permission === "denied" ? "blocked" : undefined;
}

function appleMobile() {
  const ua = navigator.userAgent;
  // iPadOS says it's a Mac, but a Mac has no touch screen.
  return /iPhone|iPad|iPod/.test(ua) || (ua.includes("Macintosh") && navigator.maxTouchPoints > 1);
}

function standalone() {
  return (
    window.matchMedia?.("(display-mode: standalone)").matches ||
    (navigator as Navigator & { standalone?: boolean }).standalone === true
  );
}

/** fromBase64url decodes the server's key. atob needs no padding. */
export function fromBase64url(s: string): Uint8Array<ArrayBuffer> {
  return Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
}

/** madeFor says whether a subscription was made for key. A browser that
 * doesn't say is taken at its word. */
function madeFor(sub: PushSubscription, key: Uint8Array): boolean {
  const theirs = sub.options?.applicationServerKey;
  if (!theirs) {
    return true;
  }
  const bytes = new Uint8Array(theirs);
  return bytes.length === key.length && bytes.every((b, i) => b === key[i]);
}

/** subscription gives this browser's push subscription for the server's
 * key, making one if there's none. */
async function subscription(key: string): Promise<PushSubscription> {
  await navigator.serviceWorker.register("/sw.js");
  const reg = await navigator.serviceWorker.ready;
  const serverKey = fromBase64url(key);
  const old = await reg.pushManager.getSubscription();
  if (old) {
    if (madeFor(old, serverKey)) {
      return old;
    }
    // Made for a key this server doesn't sign with.
    await old.unsubscribe();
  }
  return reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: serverKey });
}

/** existing gives the subscription there is, without making one. */
async function existing(): Promise<PushSubscription | null> {
  if (!("serviceWorker" in navigator)) {
    return null;
  }
  const reg = await navigator.serviceWorker.getRegistration("/");
  return (await reg?.pushManager.getSubscription()) ?? null;
}

/** turnOn asks to show notifications, then has this browser remind member
 * in group. Call it from a tap, which some browsers need to ask. */
export async function turnOn(group: string, member: string, key: string): Promise<"on" | "blocked" | "dismissed"> {
  // First, while the tap still counts: Safari asks only then.
  const permission = await Notification.requestPermission();
  if (permission === "denied") {
    return "blocked";
  }
  if (permission !== "granted") {
    return "dismissed";
  }
  const sub = await subscription(key);
  await api.remind(group, member, sub.toJSON());
  setReminding(group, member);
  return "on";
}

/** turnOff stops this browser reminding member in group. */
export async function turnOff(group: string, member: string) {
  const sub = await existing();
  if (sub) {
    await api.stopReminding(group, member, sub.endpoint);
  }
  setReminding(group, null);
  // With the last group, the browser's subscription goes too.
  if (sub && Object.keys(read()).length === 0) {
    await sub.unsubscribe().catch(() => false);
  }
}

/** resync tells the server again which browser reminds member, as browsers
 * renew their subscriptions now and then. It says whether reminders are
 * still on here: not if notifications were blocked since, or the browser
 * dropped its subscription. */
async function resync(group: string, member: string, key: string): Promise<boolean> {
  const sub = blocker() ? null : await existing();
  if (!sub || !madeFor(sub, fromBase64url(key)) || Notification.permission !== "granted") {
    setReminding(group, null);
    return false;
  }
  await api.remind(group, member, sub.toJSON());
  return true;
}

/** forgetMe stops reminding member in group here, if it did, as they say
 * they're someone else. It doesn't wait, or fail. */
export function forgetMe(group: string, member: string) {
  if (remindingAs(group) === member) {
    turnOff(group, member).catch(() => setReminding(group, null));
  }
}

export function useReminders(group: string, member: string) {
  // The server answers 404 when it sends no reminders.
  const key = useQuery({ queryKey: ["pushKey"], queryFn: api.pushKey, staleTime: Infinity, retry: false });
  const serverKey = key.data?.key;
  const [on, setOn] = useState(() => remindingAs(group) === member);
  const [why, setWhy] = useState(blocker);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<string>();

  useEffect(() => {
    if (!serverKey || remindingAs(group) !== member) {
      return;
    }
    let current = true;
    resync(group, member, serverKey).then(
      (still) => {
        if (current && !still) {
          setOn(false);
          setWhy(blocker());
        }
      },
      () => {
        // Offline: it's tried again next time.
      },
    );
    return () => {
      current = false;
    };
  }, [group, member, serverKey]);

  const toggle = async () => {
    if (!serverKey || busy) {
      return;
    }
    setBusy(true);
    setProblem(undefined);
    try {
      if (on) {
        await turnOff(group, member);
        setOn(false);
      } else {
        const result = await turnOn(group, member, serverKey);
        if (result === "on") {
          setOn(true);
        } else if (result === "blocked") {
          setWhy("blocked");
        } else {
          setProblem("Allow notifications when your browser asks, to get reminders.");
        }
      }
    } catch (err) {
      setProblem(
        err instanceof ApiError || err instanceof OfflineError
          ? say(err)
          : "This browser couldn't sign up for reminders. Try again later.",
      );
    } finally {
      setBusy(false);
    }
  };

  return { offered: key.isSuccess, blocker: why, on, busy, problem, toggle };
}

const explain: Record<Blocker, string> = {
  insecure: "Reminders need Eranos opened from a secure (https) link.",
  install:
    "On an iPhone or iPad, reminders come only to Eranos on the Home Screen. Tap Share, then Add to Home Screen, and open it from there.",
  unsupported: "This browser can't show reminders.",
  blocked: "Notifications are blocked for Eranos. Allow them in your browser's settings to get reminders.",
};

/** Reminders turns reminders on and off, for you, on this device. It shows
 * nothing when the server sends none. */
export function Reminders({ group, me }: { group: Group; me: Member }) {
  const r = useReminders(group.id, me.id);
  if (!r.offered) {
    return null;
  }
  return (
    <section aria-labelledby="reminders">
      <h2 id="reminders">Reminders</h2>
      <div className="card pad form">
        {r.blocker && !r.on ? (
          <p>{explain[r.blocker]}</p>
        ) : (
          <label className="pick">
            <input type="checkbox" role="switch" checked={r.on} disabled={r.busy} onChange={r.toggle} />
            <span>Remind me on this device when I've owed money for a week</span>
          </label>
        )}
        <p className="meta">A notification, sent between 10 in the morning and 8 at night.</p>
        <Problem>{r.problem}</Problem>
      </div>
    </section>
  );
}
