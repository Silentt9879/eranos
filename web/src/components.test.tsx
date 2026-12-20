import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AddExpense, EditExpense } from "./AddExpense";
import { timing, type Expense, type Group, type Payment } from "./api";
import { today } from "./dates";
import { FakeSocket } from "./fakeSocket";
import { GroupPage } from "./GroupPage";
import { Home } from "./Home";
import { liveTiming } from "./live";
import { PaymentDetails } from "./RecordPayment";
import { savedGroups, whoAmI } from "./storage";

const group: Group = {
  id: "G1",
  name: "Sri Petaling house",
  members: [
    { id: "JAY", name: "Jay" },
    { id: "ALI", name: "Ali" },
    { id: "MEI", name: "Mei" },
  ],
  createdAt: "2026-12-01T00:00:00Z",
};
const jay = group.members[0]!;

// The README's example: Jay paid the electricity, Mei the rent, split 2:1:1.
const electricity: Expense = {
  id: "E1",
  description: "Electricity, November",
  amount: "182.40",
  paidBy: "JAY",
  spentOn: "2026-12-01",
  shares: [
    { member: "JAY", amount: "60.80" },
    { member: "ALI", amount: "60.80" },
    { member: "MEI", amount: "60.80" },
  ],
  createdAt: "2026-12-01T10:00:00Z",
  version: 1,
};
const rent: Expense = {
  id: "E2",
  description: "Rent, December",
  amount: "2100.00",
  paidBy: "MEI",
  spentOn: "2026-12-02",
  shares: [
    { member: "JAY", amount: "1050.00" },
    { member: "ALI", amount: "525.00" },
    { member: "MEI", amount: "525.00" },
  ],
  createdAt: "2026-12-02T10:00:00Z",
  version: 1,
};

const answers: Record<string, unknown> = {
  "GET /api/groups/G1": group,
  "GET /api/groups/G1/balances": {
    balances: [
      { member: "JAY", amount: "-928.40" },
      { member: "ALI", amount: "-585.80" },
      { member: "MEI", amount: "1514.20" },
    ],
    settleUp: [
      { from: "JAY", to: "MEI", amount: "928.40" },
      { from: "ALI", to: "MEI", amount: "585.80" },
    ],
  },
  "GET /api/groups/G1/expenses": [electricity, rent],
  "GET /api/groups/G1/payments": [],
};

let fetchMock: ReturnType<typeof vi.fn>;

function answer(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

beforeEach(() => {
  timing.retryDelays = [0, 0];
  localStorage.clear();
  window.history.replaceState(null, "", "/");
  vi.stubGlobal("scrollTo", () => {});
  fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
    const key = `${init?.method ?? "GET"} ${path}`;
    return key in answers ? answer(200, answers[key]) : answer(404, { error: "not found" });
  });
  vi.stubGlobal("fetch", fetchMock);
  liveTiming.settle = 0;
  liveTiming.retryDelays = [0];
  FakeSocket.reset();
  vi.stubGlobal("WebSocket", FakeSocket);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function wrap(children: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{children}</QueryClientProvider>);
}

function sent(method: string) {
  return fetchMock.mock.calls.filter(([, init]) => init?.method === method);
}

function posts() {
  return sent("POST");
}

/** reads counts the GETs of path. */
function reads(path: string) {
  return fetchMock.mock.calls.filter(([p, init]) => p === path && (init?.method ?? "GET") === "GET").length;
}

describe("a group's page", () => {
  it("shows where you stand, what would settle it, and what happened", async () => {
    localStorage.setItem("eranos.groups", JSON.stringify([{ id: "G1", name: "House", me: "JAY" }]));
    wrap(<GroupPage id="G1" />);

    expect(await screen.findByText("You owe RM928.40")).toBeTruthy();
    expect(screen.getByText("Pay Mei RM928.40")).toBeTruthy();
    expect(screen.getByText("Ali pays Mei RM585.80")).toBeTruthy();
    // Rent was split 2:1:1, and Jay paid the electricity for three.
    const rent = (await screen.findByText("Rent, December")).closest("li")!;
    expect(within(rent).getByText("your share RM1,050.00")).toBeTruthy();
    const power = screen.getByText("Electricity, November").closest("li")!;
    expect(within(power).getByText("you lent RM121.60")).toBeTruthy();
    // Newest first.
    const items = screen.getAllByText(/^(Rent|Electricity)/).map((el) => el.textContent);
    expect(items).toEqual(["Rent, December", "Electricity, November"]);
    // The phone now remembers the group by its real name.
    expect(savedGroups()[0]).toEqual({ id: "G1", name: "Sri Petaling house", me: "JAY" });
  });

  it("shows a change made on another phone as it happens", async () => {
    localStorage.setItem("eranos.groups", JSON.stringify([{ id: "G1", name: "House", me: "JAY" }]));
    const before = answers["GET /api/groups/G1/balances"];
    try {
      wrap(<GroupPage id="G1" />);
      expect(await screen.findByText("You owe RM928.40")).toBeTruthy();
      expect(FakeSocket.last.url).toMatch(/\/api\/groups\/G1\/live$/);

      // Connected, it reads what changed while it was connecting.
      act(() => FakeSocket.last.open());
      await waitFor(() => expect(reads("/api/groups/G1/balances")).toBe(2));

      // Mei pays RM128.40 of Jay's share of the rent back to him, elsewhere.
      answers["GET /api/groups/G1/balances"] = {
        balances: [
          { member: "JAY", amount: "-800.00" },
          { member: "ALI", amount: "-585.80" },
          { member: "MEI", amount: "1385.80" },
        ],
        settleUp: [
          { from: "JAY", to: "MEI", amount: "800.00" },
          { from: "ALI", to: "MEI", amount: "585.80" },
        ],
      };
      act(() => FakeSocket.last.tell());
      expect(await screen.findByText("You owe RM800.00")).toBeTruthy();
    } finally {
      answers["GET /api/groups/G1/balances"] = before;
    }
  });

  it("says when it isn't getting changes from the others", async () => {
    localStorage.setItem("eranos.groups", JSON.stringify([{ id: "G1", name: "House", me: "JAY" }]));
    wrap(<GroupPage id="G1" />);
    await screen.findByText("You owe RM928.40");
    const status = screen.getByRole("status");
    act(() => FakeSocket.last.open());
    expect(status.textContent).toBe("");

    act(() => FakeSocket.last.drop());
    expect(status.textContent).toBe("Not getting changes from the others right now. Reconnecting…");
    await waitFor(() => expect(FakeSocket.made).toHaveLength(2));
    act(() => FakeSocket.last.open());
    expect(status.textContent).toBe("");
  });

  it("asks who you are the first time, and remembers", async () => {
    const user = userEvent.setup();
    wrap(<GroupPage id="G1" />);

    await user.click(await screen.findByRole("button", { name: "Ali" }));

    expect(await screen.findByText("You owe RM585.80")).toBeTruthy();
    expect(whoAmI("G1")).toBe("ALI");
  });

  it("opens an expense or a payment from the activity, to fix it", async () => {
    const user = userEvent.setup();
    localStorage.setItem("eranos.groups", JSON.stringify([{ id: "G1", name: "House", me: "JAY" }]));
    answers["GET /api/groups/G1/payments"] = [
      { id: "P1", from: "ALI", to: "MEI", amount: "585.80", paidOn: "2026-12-03", createdAt: "2026-12-03T10:00:00Z" },
    ];
    try {
      wrap(<GroupPage id="G1" />);

      await user.click(await screen.findByText("Rent, December"));
      const sheet = screen.getByRole("dialog", { name: "Change an expense" });
      expect(within(sheet).getByLabelText("What for")).toHaveProperty("value", "Rent, December");
      await user.click(within(sheet).getByRole("button", { name: "Close" }));

      await user.click(screen.getByText("Ali paid Mei"));
      expect(screen.getByRole("dialog", { name: "Ali paid Mei" })).toBeTruthy();
    } finally {
      answers["GET /api/groups/G1/payments"] = [];
    }
  });

  it("names a manifest that opens this group, once added to a home screen", async () => {
    const link = document.createElement("link");
    link.rel = "manifest";
    link.setAttribute("href", "/manifest.webmanifest");
    document.head.append(link);
    try {
      const { unmount } = wrap(<GroupPage id="G1" />);
      expect(link.getAttribute("href")).toBe("/g/G1/manifest.webmanifest");
      unmount();
      expect(link.getAttribute("href")).toBe("/manifest.webmanifest");
    } finally {
      link.remove();
    }
  });

  it("says plainly when a link leads nowhere", async () => {
    wrap(<GroupPage id="NOPE" />);
    expect(await screen.findByText("This link doesn't lead to a group")).toBeTruthy();
  });
});

describe("adding an expense", () => {
  it("sends the amount as a string, the split, and an Idempotency-Key", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    fetchMock.mockResolvedValueOnce(answer(201, { id: "E9" }));
    wrap(<AddExpense group={group} me={jay} onClose={onClose} />);

    await user.type(screen.getByLabelText("Amount"), "182.4");
    await user.type(screen.getByLabelText("What for"), "Electricity");
    expect(screen.getByText("RM60.80 each")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const [path, init] = posts()[0]!;
    expect(path).toBe("/api/groups/G1/expenses");
    expect(JSON.parse(init.body)).toEqual({
      description: "Electricity",
      amount: "182.40",
      paidBy: "JAY",
      spentOn: today(),
      split: { type: "equal", members: ["JAY", "ALI", "MEI"] },
    });
    expect(init.headers["Idempotency-Key"]).toMatch(/^[0-9a-f]{32}$/);
  });

  it("splits by shares, leaving out anyone with none", async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(answer(201, { id: "E9" }));
    wrap(<AddExpense group={group} me={jay} onClose={() => {}} />);

    await user.type(screen.getByLabelText("Amount"), "2100");
    await user.type(screen.getByLabelText("What for"), "Rent");
    await user.click(screen.getByLabelText("By shares"));
    await user.clear(screen.getByLabelText("Jay's shares"));
    await user.type(screen.getByLabelText("Jay's shares"), "2");
    await user.clear(screen.getByLabelText("Mei's shares"));
    await user.type(screen.getByLabelText("Mei's shares"), "0");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(JSON.parse(posts()[0]![1].body).split).toEqual({
      type: "shares",
      shares: [
        { member: "JAY", units: 2 },
        { member: "ALI", units: 1 },
      ],
    });
  });

  it("won't send parts that don't add up to the total", async () => {
    const user = userEvent.setup();
    wrap(<AddExpense group={group} me={jay} onClose={() => {}} />);

    await user.type(screen.getByLabelText("Amount"), "50");
    await user.type(screen.getByLabelText("What for"), "Dinner");
    await user.click(screen.getByLabelText("Exact amounts"));
    await user.type(screen.getByLabelText("Jay's part"), "20");
    await user.type(screen.getByLabelText("Ali's part"), "20");
    expect(screen.getByText("RM10.00 still to share out.")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(screen.getByRole("alert").textContent).toBe("The parts come to RM10.00 less than the total.");
    expect(posts()).toHaveLength(0);
  });

  it("resends with the same key after an answer that never came, so it saves once", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const offline = new TypeError("Failed to fetch");
    fetchMock
      .mockRejectedValueOnce(offline)
      .mockRejectedValueOnce(offline)
      .mockRejectedValueOnce(offline)
      .mockResolvedValueOnce(answer(200, { id: "E9" }));
    wrap(<AddExpense group={group} me={jay} onClose={onClose} />);

    await user.type(screen.getByLabelText("Amount"), "80");
    await user.type(screen.getByLabelText("What for"), "Petrol");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect((await screen.findByRole("alert")).textContent).toMatch(/^Couldn't reach Eranos/);
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const keys = new Set(posts().map(([, init]) => init.headers["Idempotency-Key"]));
    expect(posts()).toHaveLength(4);
    expect(keys.size).toBe(1);
  });
});

describe("starting a group", () => {
  it("makes the group, remembers you in it, and opens it", async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(answer(201, { ...group, id: "NEW" }));
    wrap(<Home />);

    await user.type(screen.getByLabelText("The group's name"), "Sri Petaling house");
    await user.type(screen.getByLabelText("Your name"), "jay ");
    await user.type(screen.getByLabelText("Person 2"), "Ali");
    await user.type(screen.getByLabelText("Person 3"), "Mei");
    await user.click(screen.getByRole("button", { name: "Start the group" }));

    await waitFor(() => expect(window.location.pathname).toBe("/g/NEW"));
    expect(JSON.parse(posts()[0]![1].body)).toEqual({ name: "Sri Petaling house", members: ["jay", "Ali", "Mei"] });
    expect(whoAmI("NEW")).toBe("JAY");
  });

  it("catches a name on the list twice before sending", async () => {
    const user = userEvent.setup();
    wrap(<Home />);

    await user.type(screen.getByLabelText("The group's name"), "House");
    await user.type(screen.getByLabelText("Your name"), "Jay");
    await user.type(screen.getByLabelText("Person 2"), "JAY");
    await user.click(screen.getByRole("button", { name: "Start the group" }));

    expect(screen.getByRole("alert").textContent).toBe("JAY is on the list twice.");
    expect(posts()).toHaveLength(0);
  });
});

describe("trying an example house", () => {
  it("makes the house, and opens it as Jay, on the group itself", async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(async (path: string) =>
      answer(201, path === "/api/groups" ? { ...group, id: "EX", name: "Example house" } : {}),
    );
    wrap(<Home />);

    await user.click(screen.getByRole("button", { name: "Try an example house" }));

    await waitFor(() => expect(window.location.pathname).toBe("/g/EX"));
    expect(posts()).toHaveLength(6);
    expect(whoAmI("EX")).toBe("JAY");
    expect(savedGroups()[0]).toEqual({ id: "EX", name: "Example house", me: "JAY" });
    // Not as a group just started, which opens on its link to send.
    expect(window.history.state).toBeNull();
  });

  it("says so when the server can't be reached, and stays put", async () => {
    const user = userEvent.setup();
    fetchMock.mockRejectedValue(new TypeError("Failed to fetch"));
    wrap(<Home />);

    await user.click(screen.getByRole("button", { name: "Try an example house" }));

    expect((await screen.findByRole("alert")).textContent).toBe(
      "Couldn't reach Eranos. Check your connection, then try again.",
    );
    expect(window.location.pathname).toBe("/");
    expect(savedGroups()).toEqual([]);
    expect(screen.getByRole("button", { name: "Try an example house" })).toHaveProperty("disabled", false);
  });
});

describe("fixing a mistake", () => {
  it("opens an equal split as one, and sends the change with the version it was read at", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    fetchMock.mockResolvedValueOnce(answer(200, { ...electricity, amount: "180.00", version: 2 }));
    wrap(<EditExpense group={group} me={jay} expense={electricity} onClose={onClose} />);

    expect(screen.getByLabelText("Amount")).toHaveProperty("value", "182.40");
    expect(screen.getByLabelText("Equally")).toHaveProperty("checked", true);
    for (const name of ["Jay", "Ali", "Mei"]) {
      expect(screen.getByLabelText(name, { exact: true })).toHaveProperty("checked", true);
    }
    await user.clear(screen.getByLabelText("Amount"));
    await user.type(screen.getByLabelText("Amount"), "180");
    await user.click(screen.getByRole("button", { name: "Save the change" }));

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const [path, init] = sent("PUT")[0]!;
    expect(path).toBe("/api/groups/G1/expenses/E1");
    expect(init.headers["If-Match"]).toBe('"1"');
    expect(init.headers["Idempotency-Key"]).toBeUndefined();
    expect(JSON.parse(init.body)).toEqual({
      description: "Electricity, November",
      amount: "180.00",
      paidBy: "JAY",
      spentOn: "2026-12-01",
      split: { type: "equal", members: ["JAY", "ALI", "MEI"] },
    });
  });

  it("opens any other split as exact amounts", () => {
    wrap(<EditExpense group={group} me={jay} expense={rent} onClose={() => {}} />);

    expect(screen.getByLabelText("Exact amounts")).toHaveProperty("checked", true);
    expect(screen.getByLabelText("Jay's part")).toHaveProperty("value", "1050.00");
    expect(screen.getByLabelText("Mei's part")).toHaveProperty("value", "525.00");
    expect(screen.getByText("The parts add up to the total.")).toBeTruthy();
  });

  it("sends nothing when nothing was changed", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    wrap(<EditExpense group={group} me={jay} expense={rent} onClose={onClose} />);

    await user.click(screen.getByRole("button", { name: "Save the change" }));

    expect(onClose).toHaveBeenCalled();
    expect(sent("PUT")).toHaveLength(0);
  });

  it("says when someone changed it first, and starts again from their version", async () => {
    const user = userEvent.setup();
    const theirs = {
      ...electricity,
      amount: "200.00",
      shares: [
        { member: "JAY", amount: "66.67" },
        { member: "ALI", amount: "66.67" },
        { member: "MEI", amount: "66.66" },
      ],
      version: 2,
    };
    fetchMock
      .mockResolvedValueOnce(answer(412, { error: "the expense has changed since you read it" }))
      .mockResolvedValueOnce(answer(200, [theirs, rent]));
    wrap(<EditExpense group={group} me={jay} expense={electricity} onClose={() => {}} />);

    await user.clear(screen.getByLabelText("Amount"));
    await user.type(screen.getByLabelText("Amount"), "180");
    await user.click(screen.getByRole("button", { name: "Save the change" }));

    expect((await screen.findByRole("status")).textContent).toMatch(/^Someone changed this expense/);
    expect(screen.getByLabelText("Amount")).toHaveProperty("value", "200.00");
    expect(screen.getByLabelText("Equally")).toHaveProperty("checked", true);
    expect(screen.queryByRole("alert")).toBeNull();

    // A change made now is made to their version.
    fetchMock.mockResolvedValueOnce(answer(200, { ...theirs, version: 3 }));
    await user.clear(screen.getByLabelText("Amount"));
    await user.type(screen.getByLabelText("Amount"), "190");
    await user.click(screen.getByRole("button", { name: "Save the change" }));
    await waitFor(() => expect(sent("PUT")).toHaveLength(2));
    expect(sent("PUT")[1]![1].headers["If-Match"]).toBe('"2"');
  });

  it("deletes only on a second tap", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }));
    wrap(<EditExpense group={group} me={jay} expense={electricity} onClose={onClose} />);

    await user.click(screen.getByRole("button", { name: "Delete this expense" }));
    expect(sent("DELETE")).toHaveLength(0);
    expect(screen.getByText(/^Delete “Electricity, November” for everyone\?/)).toBeTruthy();
    expect(document.activeElement?.textContent).toBe("Keep it");
    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const [path, init] = sent("DELETE")[0]!;
    expect(path).toBe("/api/groups/G1/expenses/E1");
    expect(init.headers["If-Match"]).toBe('"1"');
  });

  it("deletes a payment, which needs no version", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const payment: Payment = {
      id: "P1",
      from: "JAY",
      to: "MEI",
      amount: "928.40",
      paidOn: "2026-12-03",
      createdAt: "2026-12-03T10:00:00Z",
    };
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }));
    wrap(<PaymentDetails group={group} me={jay} payment={payment} onClose={onClose} />);

    expect(screen.getByRole("dialog", { name: "You paid Mei" })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Delete this payment" }));
    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const [path, init] = sent("DELETE")[0]!;
    expect(path).toBe("/api/groups/G1/payments/P1");
    expect(init.headers["If-Match"]).toBeUndefined();
  });
});
