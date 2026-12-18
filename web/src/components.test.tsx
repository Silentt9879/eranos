import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AddExpense } from "./AddExpense";
import { timing, type Group } from "./api";
import { today } from "./dates";
import { GroupPage } from "./GroupPage";
import { Home } from "./Home";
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
  "GET /api/groups/G1/expenses": [
    {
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
    },
    {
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
    },
  ],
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
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function wrap(children: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{children}</QueryClientProvider>);
}

function posts() {
  return fetchMock.mock.calls.filter(([, init]) => init?.method === "POST");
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

  it("asks who you are the first time, and remembers", async () => {
    const user = userEvent.setup();
    wrap(<GroupPage id="G1" />);

    await user.click(await screen.findByRole("button", { name: "Ali" }));

    expect(await screen.findByText("You owe RM585.80")).toBeTruthy();
    expect(whoAmI("G1")).toBe("ALI");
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
