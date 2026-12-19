import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, Draft, OfflineError, say, stale, timing, type Expense } from "./api";

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

const expense = { description: "Petrol", amount: "80.00", paidBy: "JAY", spentOn: "2026-12-19" };

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  timing.retryDelays = [0, 0];
  fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("saving", () => {
  it("resends with the same key and body when the connection drops", async () => {
    fetchMock
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValueOnce(json(503, { error: "unavailable" }))
      .mockResolvedValueOnce(json(201, { id: "E1", ...expense }));

    const saved = await api.addExpense("G1", expense, "key-1");

    expect(saved.id).toBe("E1");
    expect(fetchMock).toHaveBeenCalledTimes(3);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe("/api/groups/G1/expenses");
      expect(init.method).toBe("POST");
      expect(init.headers["Idempotency-Key"]).toBe("key-1");
      expect(init.body).toBe(JSON.stringify(expense));
    }
  });

  it("gives up after three tries", async () => {
    fetchMock.mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(api.addExpense("G1", expense, "key-1")).rejects.toBeInstanceOf(OfflineError);
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it("doesn't resend what the server refused", async () => {
    fetchMock.mockResolvedValue(json(400, { error: "the amount must be more than zero" }));
    const err = await api.addExpense("G1", expense, "key-1").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(say(err)).toBe("The amount must be more than zero.");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("never resends a request without a key, which could save twice", async () => {
    fetchMock.mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(api.createGroup("House", ["Jay"])).rejects.toBeInstanceOf(OfflineError);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("puts the group's ID in the path safely", async () => {
    fetchMock.mockResolvedValue(json(200, []));
    await api.expenses("a/b?c");
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/groups/a%2Fb%3Fc/expenses");
  });
});

describe("changing and deleting", () => {
  const saved: Expense = { id: "E/1", ...expense, shares: [], createdAt: "2026-12-19T10:00:00Z", version: 3 };

  it("sends a change with the version it was read at, and resends it safely", async () => {
    fetchMock.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(json(200, saved));

    await api.changeExpense("G1", saved, expense);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe("/api/groups/G1/expenses/E%2F1");
      expect(init.method).toBe("PUT");
      expect(init.headers["If-Match"]).toBe('"3"');
      expect(init.body).toBe(JSON.stringify(expense));
    }
  });

  it("takes a 204 as done, and a delete of something already gone too", async () => {
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }));
    await expect(api.deleteExpense("G1", saved)).resolves.toBeUndefined();
    fetchMock.mockResolvedValueOnce(json(404, { error: "not found" }));
    await expect(api.deleteExpense("G1", saved)).resolves.toBeUndefined();
  });

  it("doesn't take a conflict as done", async () => {
    fetchMock.mockResolvedValue(json(412, { error: "the expense has changed since you read it" }));
    const err = await api.deleteExpense("G1", saved).catch((e: unknown) => e);
    expect(stale(err)).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});

describe("Draft", () => {
  it("keeps one key while the request stays the same, and makes a new one when it changes", () => {
    const draft = new Draft();
    const first = draft.keyFor(expense);
    expect(first).toMatch(/^[0-9a-f]{32}$/);
    expect(draft.keyFor({ ...expense })).toBe(first);
    const changed = draft.keyFor({ ...expense, amount: "90.00" });
    expect(changed).not.toBe(first);
    expect(draft.keyFor({ ...expense, amount: "90.00" })).toBe(changed);
  });
});

describe("say", () => {
  it("speaks plainly about every error", () => {
    expect(say(new OfflineError())).toMatch(/^Couldn't reach Eranos/);
    expect(say(new ApiError(409, "someone in the group already has that name"))).toBe(
      "Someone in the group already has that name.",
    );
    expect(say(new Error("boom"))).toBe("Something went wrong. Try again.");
  });
});
