import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { timing, type Group } from "./api";
import { daysBefore, makeExample } from "./example";

const house: Group = {
  id: "EX",
  name: "Example house",
  members: [
    { id: "M1", name: "Jay" },
    { id: "M2", name: "Ali" },
    { id: "M3", name: "Mei" },
  ],
  createdAt: "2026-12-20T00:00:00Z",
};

function answer(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("daysBefore", () => {
  it("counts back across months, leap days and years", () => {
    expect(daysBefore("2026-12-20", 0)).toBe("2026-12-20");
    expect(daysBefore("2026-12-20", 12)).toBe("2026-12-08");
    expect(daysBefore("2026-03-01", 1)).toBe("2026-02-28");
    expect(daysBefore("2028-03-01", 1)).toBe("2028-02-29");
    expect(daysBefore("2027-01-05", 9)).toBe("2026-12-27");
  });
});

describe("the example house", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    timing.retryDelays = [0, 0];
    fetchMock = vi.fn(async (path: string) => answer(201, path === "/api/groups" ? house : {}));
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function calls() {
    return fetchMock.mock.calls.map((call) => {
      const [path, init] = call as [string, RequestInit];
      return {
        path,
        key: (init.headers as Record<string, string>)["Idempotency-Key"],
        body: JSON.parse(init.body as string),
      };
    });
  }

  it("is a house of three with a month of bills, sent in the order they happened", async () => {
    const { group, me } = await makeExample("2026-12-20");
    expect(group).toEqual(house);
    expect(me).toBe("M1");

    const sent = calls();
    expect(sent[0]).toEqual({ path: "/api/groups", key: undefined, body: { name: "Example house", members: ["Jay", "Ali", "Mei"] } });
    expect(sent.slice(1).map((c) => c.path)).toEqual([
      "/api/groups/EX/expenses",
      "/api/groups/EX/expenses",
      "/api/groups/EX/expenses",
      "/api/groups/EX/expenses",
      "/api/groups/EX/payments",
    ]);
    expect(sent[1]!.body).toEqual({
      description: "Rent",
      amount: "2100.00",
      paidBy: "M3",
      spentOn: "2026-12-08",
      split: {
        type: "shares",
        shares: [
          { member: "M1", units: 2 },
          { member: "M2", units: 1 },
          { member: "M3", units: 1 },
        ],
      },
    });
    expect(sent.slice(2, 5).map((c) => [c.body.description, c.body.amount, c.body.paidBy, c.body.spentOn])).toEqual([
      ["Electricity", "182.40", "M1", "2026-12-11"],
      ["Wi-Fi", "129.00", "M2", "2026-12-14"],
      ["Groceries at Jaya Grocer", "86.50", "M3", "2026-12-18"],
    ]);
    expect(sent[5]!.body).toEqual({ from: "M2", to: "M3", amount: "500.00", paidOn: "2026-12-19" });

    // Each add carries a key of its own, so a resend saves it once.
    const keys = sent.slice(1).map((c) => c.key);
    expect(keys.every((k) => /^[0-9a-f]{32}$/.test(k ?? ""))).toBe(true);
    expect(new Set(keys).size).toBe(5);
  });

  it("stops at the first thing refused", async () => {
    fetchMock.mockImplementation(async (path: string) =>
      path === "/api/groups" ? answer(201, house) : answer(400, { error: "the amount must be more than 0" }),
    );
    await expect(makeExample("2026-12-20")).rejects.toThrow("the amount must be more than 0");
    expect(calls()).toHaveLength(2);
  });

  it("waits for the payment too, and says if it was refused", async () => {
    fetchMock.mockImplementation(async (path: string) =>
      path.endsWith("/payments") ? answer(400, { error: "nobody can pay themselves" }) : answer(201, path === "/api/groups" ? house : {}),
    );
    await expect(makeExample("2026-12-20")).rejects.toThrow("nobody can pay themselves");
  });

  it("finds its people by name, whatever order they come back in", async () => {
    fetchMock.mockImplementation(async (path: string) =>
      answer(201, path === "/api/groups" ? { ...house, members: [...house.members].reverse() } : {}),
    );
    const { me } = await makeExample("2026-12-20");
    expect(me).toBe("M1");
    expect(calls()[2]!.body.paidBy).toBe("M1");
  });
});
