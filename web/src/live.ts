// Live updates. While a group's page is open, the server tells it over a
// WebSocket each time the group changes, and the page reads the group again
// over the API. The news says nothing more than that: what the page shows
// always comes from the API, so a message lost, or a connection dropped,
// can't leave it showing something wrong for long.

import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";

/** How long to wait before each reconnect, in milliseconds, the last one
 * repeated; and how long to gather news before reading the group again, so
 * that changes close together are read once. Tests shorten them. */
export const liveTiming = { retryDelays: [1000, 2000, 5000, 10000, 30000], settle: 100 };

/** "connecting" until the first connection opens, "live" while one is
 * open, and "reconnecting" once one has failed or closed. */
export type LiveState = "connecting" | "live" | "reconnecting";

/** liveURL is where the page watches a group: its own server, over wss:
 * when the page came over https:. */
export function liveURL(groupId: string, page: Pick<Location, "protocol" | "host"> = window.location): string {
  const scheme = page.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${page.host}/api/groups/${encodeURIComponent(groupId)}/live`;
}

/** useLive keeps the group's queries up to date with changes made on other
 * phones, for as long as the page is open, and says how that's going. */
export function useLive(groupId: string): LiveState {
  const client = useQueryClient();
  const [state, setState] = useState<LiveState>("connecting");

  useEffect(() => {
    let socket: WebSocket | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let settle: ReturnType<typeof setTimeout> | undefined;
    let failures = 0;

    const refresh = () => {
      settle ??= setTimeout(() => {
        settle = undefined;
        void client.invalidateQueries({ queryKey: ["group", groupId] });
      }, liveTiming.settle);
    };

    const connect = () => {
      clearTimeout(retry);
      retry = undefined;
      const s = new WebSocket(liveURL(groupId));
      socket = s;
      s.onopen = () => {
        failures = 0;
        setState("live");
        // What changed while there was no connection, or while this one
        // was opening, is read now.
        refresh();
      };
      s.onmessage = refresh;
      s.onclose = () => {
        socket = undefined;
        setState("reconnecting");
        const delays = liveTiming.retryDelays;
        const delay = delays[Math.min(failures, delays.length - 1)] ?? 0;
        failures++;
        // Spread out, so that the browsers a restart dropped all at once
        // don't all come back at once.
        retry = setTimeout(connect, delay * (0.75 + Math.random() / 2));
      };
    };

    // Back on the page, or back online: try now, rather than wait out the
    // delay, which may have grown long while the phone slept.
    const now = () => {
      if (!socket && document.visibilityState === "visible" && navigator.onLine !== false) {
        connect();
      }
    };

    connect();
    document.addEventListener("visibilitychange", now);
    window.addEventListener("online", now);
    return () => {
      document.removeEventListener("visibilitychange", now);
      window.removeEventListener("online", now);
      clearTimeout(retry);
      clearTimeout(settle);
      const s = socket;
      socket = undefined;
      if (s) {
        s.onmessage = null;
        s.onclose = null;
        // Closed while opening, a WebSocket logs an error: close it once open.
        if (s.readyState === WebSocket.CONNECTING) {
          s.onopen = () => s.close();
        } else {
          s.onopen = null;
          s.close();
        }
      }
    };
  }, [client, groupId]);

  return state;
}
