import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FakeSocket } from "./fakeSocket";
import { liveTiming, liveURL, useLive } from "./live";

let client: QueryClient;
let refetched: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.useFakeTimers();
  // No spread: each delay is as given.
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  liveTiming.retryDelays = [1000, 2000, 5000];
  liveTiming.settle = 100;
  FakeSocket.reset();
  vi.stubGlobal("WebSocket", FakeSocket);
  client = new QueryClient();
  refetched = vi.fn(async () => {});
  client.invalidateQueries = refetched as unknown as QueryClient["invalidateQueries"];
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function watch(groupId = "G1") {
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return renderHook(() => useLive(groupId), { wrapper });
}

/** wait moves the clock on, letting what each timer starts run, as time
 * passing would. */
const wait = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

describe("live updates", () => {
  it("watches the group on the page's own server", () => {
    expect(liveURL("G1", { protocol: "http:", host: "127.0.0.1:8080" })).toBe("ws://127.0.0.1:8080/api/groups/G1/live");
    expect(liveURL("a/b c", { protocol: "https:", host: "eranos.example" })).toBe(
      "wss://eranos.example/api/groups/a%2Fb%20c/live",
    );
    watch("G1");
    expect(FakeSocket.last.url).toBe(`ws://${window.location.host}/api/groups/G1/live`);
  });

  it("reads the group again once connected, and on news, once for news close together", async () => {
    const { result } = watch();
    expect(result.current).toBe("connecting");

    act(() => FakeSocket.last.open());
    expect(result.current).toBe("live");
    // Whatever changed while it was connecting.
    await wait(100);
    expect(refetched).toHaveBeenCalledTimes(1);
    expect(refetched).toHaveBeenCalledWith({ queryKey: ["group", "G1"] });

    act(() => {
      FakeSocket.last.tell();
      FakeSocket.last.tell();
    });
    await wait(50);
    act(() => FakeSocket.last.tell());
    expect(refetched).toHaveBeenCalledTimes(1);
    await wait(50);
    expect(refetched).toHaveBeenCalledTimes(2);

    await wait(10_000);
    expect(refetched).toHaveBeenCalledTimes(2);
    expect(FakeSocket.made).toHaveLength(1);
  });

  it("reconnects when the connection drops, waiting longer each time it fails, and says so", async () => {
    const { result } = watch();
    act(() => FakeSocket.last.open());
    act(() => FakeSocket.last.drop(1001));
    expect(result.current).toBe("reconnecting");

    for (const delay of [1000, 2000, 5000, 5000]) {
      await wait(delay - 1);
      const before = FakeSocket.made.length;
      await wait(1);
      expect(FakeSocket.made).toHaveLength(before + 1);
      act(() => FakeSocket.last.drop());
      expect(result.current).toBe("reconnecting");
    }

    // Once it's back, it reads what it missed, and a drop waits the
    // shortest time again.
    await wait(5000);
    act(() => FakeSocket.last.open());
    expect(result.current).toBe("live");
    await wait(100);
    expect(refetched).toHaveBeenCalledTimes(2);
    act(() => FakeSocket.last.drop());
    const before = FakeSocket.made.length;
    await wait(1000);
    expect(FakeSocket.made).toHaveLength(before + 1);
  });

  it("spreads reconnects out", async () => {
    vi.spyOn(Math, "random").mockReturnValue(0);
    watch();
    act(() => FakeSocket.last.drop());
    await wait(749);
    expect(FakeSocket.made).toHaveLength(1);
    await wait(1);
    expect(FakeSocket.made).toHaveLength(2);
  });

  it("tries again at once when the page is shown again, or the phone is back online", async () => {
    watch();
    act(() => FakeSocket.last.drop());
    expect(FakeSocket.made).toHaveLength(1);

    act(() => document.dispatchEvent(new Event("visibilitychange")));
    expect(FakeSocket.made).toHaveLength(2);
    act(() => FakeSocket.last.drop());
    act(() => window.dispatchEvent(new Event("online")));
    expect(FakeSocket.made).toHaveLength(3);

    // With a connection opening or open, there's nothing to do.
    act(() => document.dispatchEvent(new Event("visibilitychange")));
    act(() => FakeSocket.last.open());
    act(() => window.dispatchEvent(new Event("online")));
    expect(FakeSocket.made).toHaveLength(3);
    // And the reconnect it was waiting for was called off.
    await wait(10_000);
    expect(FakeSocket.made).toHaveLength(3);
  });

  it("closes the connection when the page goes, and doesn't come back", async () => {
    const { unmount } = watch();
    const socket = FakeSocket.last;
    act(() => socket.open());
    act(() => socket.tell());
    unmount();
    expect(socket.closed).toBe(true);
    await wait(60_000);
    expect(FakeSocket.made).toHaveLength(1);
    expect(refetched).not.toHaveBeenCalled();
  });

  it("closes a connection still opening when the page goes, once it opens", async () => {
    const { unmount } = watch();
    const socket = FakeSocket.last;
    unmount();
    expect(socket.closed).toBe(false);
    act(() => socket.open());
    expect(socket.closed).toBe(true);
    await wait(60_000);
    expect(FakeSocket.made).toHaveLength(1);
    expect(refetched).not.toHaveBeenCalled();
  });

  it("stops waiting to reconnect when the page goes", async () => {
    const { unmount } = watch();
    act(() => FakeSocket.last.drop());
    unmount();
    await wait(60_000);
    act(() => window.dispatchEvent(new Event("online")));
    expect(FakeSocket.made).toHaveLength(1);
  });
});
