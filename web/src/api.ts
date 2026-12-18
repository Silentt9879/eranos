// The API client. The app is served by the same server as the API, so every
// call goes to the page's own origin.

export type Member = { id: string; name: string };
export type Group = { id: string; name: string; members: Member[]; createdAt: string };
export type Share = { member: string; amount: string };
export type Expense = {
  id: string;
  description: string;
  amount: string;
  paidBy: string;
  spentOn: string;
  shares: Share[];
  createdAt: string;
};
export type Payment = { id: string; from: string; to: string; amount: string; paidOn: string; createdAt: string };
export type Balance = { member: string; amount: string };
export type Transfer = { from: string; to: string; amount: string };
export type Balances = { balances: Balance[]; settleUp: Transfer[] };

export type Split =
  | { type: "equal"; members: string[] }
  | { type: "shares"; shares: { member: string; units: number }[] }
  | { type: "exact"; amounts: { member: string; amount: string }[] };

export type NewExpense = { description: string; amount: string; paidBy: string; spentOn: string; split?: Split };
export type NewPayment = { from: string; to: string; amount: string; paidOn: string };

/** ApiError is a request the server refused. Its message is the server's,
 * which is written for people: "someone in the group already has that name". */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/** OfflineError means the server couldn't be reached, even after retrying. */
export class OfflineError extends Error {
  constructor() {
    super("couldn't reach the server");
    this.name = "OfflineError";
  }
}

/** How long to wait before each resend, in milliseconds. Tests shorten it. */
export const timing = { retryDelays: [400, 1500] };

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

async function call<T>(method: string, path: string, body?: unknown, key?: string): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  if (key) {
    headers["Idempotency-Key"] = key;
  }
  // The same bytes each time: the server fingerprints the body with the key.
  const init: RequestInit = { method, headers, body: body === undefined ? undefined : JSON.stringify(body) };
  // Only a request with a key is resent by hand: the server saves it once
  // however often it arrives. Reads are retried by React Query instead.
  const delays = key ? timing.retryDelays : [];

  for (let attempt = 0; ; attempt++) {
    const delay = delays[attempt];
    let res: Response;
    try {
      res = await fetch(path, init);
    } catch {
      // The connection failed: the request may or may not have arrived.
      if (delay !== undefined) {
        await sleep(delay);
        continue;
      }
      throw new OfflineError();
    }
    if (res.status >= 502 && res.status <= 504 && delay !== undefined) {
      await sleep(delay);
      continue;
    }
    if (!res.ok) {
      throw new ApiError(res.status, await messageOf(res));
    }
    return (await res.json()) as T;
  }
}

async function messageOf(res: Response): Promise<string> {
  try {
    const body: unknown = await res.json();
    if (body && typeof body === "object" && "error" in body && typeof body.error === "string") {
      return body.error;
    }
  } catch {
    // Not JSON: a proxy's error page, say.
  }
  return `the server answered ${res.status}`;
}

const groupPath = (id: string) => `/api/groups/${encodeURIComponent(id)}`;

export const api = {
  createGroup: (name: string, members: string[]) => call<Group>("POST", "/api/groups", { name, members }),
  group: (id: string) => call<Group>("GET", groupPath(id)),
  addMember: (id: string, name: string) => call<Member>("POST", `${groupPath(id)}/members`, { name }),
  expenses: (id: string) => call<Expense[]>("GET", `${groupPath(id)}/expenses`),
  addExpense: (id: string, expense: NewExpense, key: string) =>
    call<Expense>("POST", `${groupPath(id)}/expenses`, expense, key),
  payments: (id: string) => call<Payment[]>("GET", `${groupPath(id)}/payments`),
  addPayment: (id: string, payment: NewPayment, key: string) =>
    call<Payment>("POST", `${groupPath(id)}/payments`, payment, key),
  balances: (id: string) => call<Balances>("GET", `${groupPath(id)}/balances`),
};

/** newKey makes a random Idempotency-Key. crypto.getRandomValues works on
 * any page, where crypto.randomUUID needs HTTPS or localhost. */
export function newKey(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

/** A Draft hands out the Idempotency-Key for one form's request. It keeps
 * the key while the request stays the same, so a second tap, or a resend
 * after an answer that never came, saves once. It makes a new key when the
 * request changes, since the server refuses a key reused for another one. */
export class Draft {
  private request = "";
  private key = "";

  keyFor(request: unknown): string {
    const json = JSON.stringify(request);
    if (json !== this.request) {
      this.request = json;
      this.key = newKey();
    }
    return this.key;
  }
}

/** say turns an error into a sentence for people. */
export function say(err: unknown): string {
  if (err instanceof OfflineError) {
    return "Couldn't reach Eranos. Check your connection, then try again.";
  }
  if (err instanceof ApiError) {
    return err.message.charAt(0).toUpperCase() + err.message.slice(1) + ".";
  }
  return "Something went wrong. Try again.";
}
