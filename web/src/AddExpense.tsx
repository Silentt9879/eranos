import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type FormEvent } from "react";
import { api, ApiError, Draft, stale, type Expense, type Group, type Member, type NewExpense } from "./api";
import { today } from "./dates";
import { eachOf, fromAPI, parse, rm, splitEqually, toAPI } from "./money";
import { ConfirmDelete, Problem, Sheet } from "./ui";

type Mode = "equal" | "shares" | "exact";

const modes: { mode: Mode; label: string }[] = [
  { mode: "equal", label: "Equally" },
  { mode: "shares", label: "By shares" },
  { mode: "exact", label: "Exact amounts" },
];

/** AddExpense is the sheet for something someone paid. The usual case
 * takes three steps: the amount, what it was for, and Save. */
export function AddExpense({ group, me, onClose }: { group: Group; me: Member; onClose: () => void }) {
  return (
    <Sheet title="Add an expense" onClose={onClose}>
      <ExpenseForm group={group} me={me} onDone={onClose} />
    </Sheet>
  );
}

/** EditExpense is the sheet for fixing a mistake: changing an expense, or
 * deleting it. If someone else changes it while it's open here, saving is
 * refused rather than undo their change unseen: the sheet says so, and
 * starts again from their version. */
export function EditExpense({
  group,
  me,
  expense,
  onClose,
}: {
  group: Group;
  me: Member;
  expense: Expense;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [base, setBase] = useState<Expense | null>(expense);
  const [notice, setNotice] = useState("");

  async function reload() {
    const now = await api.expenses(group.id).then(
      (all) => all.find((e) => e.id === expense.id) ?? null,
      () => undefined,
    );
    void qc.invalidateQueries({ queryKey: ["group", group.id] });
    if (now === undefined) {
      setNotice("Someone changed this expense while you had it open. Check your connection, then open it again.");
      return;
    }
    setBase(now);
    setNotice(
      now
        ? "Someone changed this expense while you had it open. Here it is now: make your change again if it's still needed."
        : "Someone deleted this expense while you had it open.",
    );
  }

  return (
    <Sheet title={base ? "Change an expense" : "Expense deleted"} onClose={onClose}>
      {notice && (
        <p className="notice" role="status">
          {notice}
        </p>
      )}
      {base ? (
        // A new version starts the form afresh, from what it says now.
        <ExpenseForm key={base.version} group={group} me={me} existing={base} onDone={onClose} onStale={reload} />
      ) : (
        <button className="secondary big" onClick={onClose}>
          Close
        </button>
      )}
    </Sheet>
  );
}

/** start gives the form's fields for an expense already saved. An equal
 * split shows as one when splitting it equally again would give exactly
 * the same parts. Any other split shows as exact amounts. */
function start(group: Group, e: Expense) {
  const total = fromAPI(e.amount);
  const sharing = group.members.filter((m) => e.shares.some((s) => s.member === m.id)).map((m) => m.id);
  const equal = splitEqually(total, sharing.length);
  const isEqual =
    e.shares.length === sharing.length &&
    e.shares.every((s, i) => s.member === sharing[i] && fromAPI(s.amount) === equal[i]);
  return {
    amount: toAPI(total),
    mode: (isEqual ? "equal" : "exact") as Mode,
    included: new Set(isEqual ? sharing : group.members.map((m) => m.id)),
    parts: Object.fromEntries(e.shares.map((s) => [s.member, toAPI(fromAPI(s.amount))])),
  };
}

/** ExpenseForm adds an expense, or, given one already saved, changes or
 * deletes it. */
function ExpenseForm({
  group,
  me,
  existing,
  onDone,
  onStale,
}: {
  group: Group;
  me: Member;
  existing?: Expense;
  onDone: () => void;
  onStale?: () => void;
}) {
  const qc = useQueryClient();
  const [draft] = useState(() => new Draft());
  const [first] = useState(() => (existing ? start(group, existing) : null));
  const [amount, setAmount] = useState(first?.amount ?? "");
  const [description, setDescription] = useState(existing?.description ?? "");
  const [paidBy, setPaidBy] = useState(existing?.paidBy ?? me.id);
  const [spentOn, setSpentOn] = useState(() => existing?.spentOn ?? today());
  const [mode, setMode] = useState<Mode>(first?.mode ?? "equal");
  const [included, setIncluded] = useState(() => first?.included ?? new Set(group.members.map((m) => m.id)));
  const [units, setUnits] = useState<Record<string, string>>({});
  const [parts, setParts] = useState<Record<string, string>>(first?.parts ?? {});
  const [problem, setProblem] = useState("");
  const amountId = useId();
  const paidById = useId();
  const total = parse(amount);
  // What Save would send if nothing were changed.
  const [unchanged] = useState(() => JSON.stringify(request()));

  const done = async () => {
    await qc.invalidateQueries({ queryKey: ["group", group.id] });
    onDone();
  };
  // Someone changed or deleted the expense first.
  const overtaken = (err: unknown) => stale(err) || (err instanceof ApiError && err.status === 404);
  const save = useMutation({
    mutationFn: (e: NewExpense) =>
      existing ? api.changeExpense(group.id, existing, e) : api.addExpense(group.id, e, draft.keyFor(e)),
    onSuccess: done,
    onError: (err) => existing && overtaken(err) && onStale?.(),
  });
  const remove = useMutation({
    mutationFn: (e: Expense) => api.deleteExpense(group.id, e),
    onSuccess: done,
    onError: (err) => overtaken(err) && onStale?.(),
  });

  // The request the form describes, or what's wrong with it.
  function request(): NewExpense | string {
    if (total === null || total <= 0n) {
      return "Enter the amount, like 12.50.";
    }
    const what = description.trim();
    if (!what) {
      return "Say what it was for.";
    }
    const expense = { description: what, amount: toAPI(total), paidBy, spentOn: spentOn || today() };
    switch (mode) {
      case "equal": {
        // Name everyone, even when it's the whole group: the split is
        // between the people shown here, whoever joins meanwhile.
        const members = group.members.filter((m) => included.has(m.id)).map((m) => m.id);
        if (members.length === 0) {
          return "Pick at least one person to split it between.";
        }
        return { ...expense, split: { type: "equal", members } };
      }
      case "shares": {
        const shares = [];
        for (const m of group.members) {
          const text = (units[m.id] ?? "1").trim();
          if (text === "" || /^0+$/.test(text)) {
            continue;
          }
          if (!/^\d{1,4}$/.test(text) || Number(text) > 1000) {
            return `${m.name}'s shares must be a whole number, up to 1000.`;
          }
          shares.push({ member: m.id, units: Number(text) });
        }
        if (shares.length === 0) {
          return "Give at least one person a share.";
        }
        return { ...expense, split: { type: "shares", shares } };
      }
      case "exact": {
        const amounts = [];
        let sum = 0n;
        for (const m of group.members) {
          const text = (parts[m.id] ?? "").trim();
          if (!text) {
            continue;
          }
          const part = parse(text);
          if (part === null) {
            return `${m.name}'s part isn't an amount.`;
          }
          if (part > 0n) {
            amounts.push({ member: m.id, amount: toAPI(part) });
            sum += part;
          }
        }
        if (sum !== total) {
          return sum < total
            ? `The parts come to ${rm(total - sum)} less than the total.`
            : `The parts come to ${rm(sum - total)} more than the total.`;
        }
        return { ...expense, split: { type: "exact", amounts } };
      }
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    const r = request();
    if (typeof r === "string") {
      setProblem(r);
      return;
    }
    setProblem("");
    if (existing && JSON.stringify(r) === unchanged) {
      onDone();
      return;
    }
    save.mutate(r);
  }

  const partsSum = group.members.reduce((sum, m) => sum + (parse(parts[m.id] ?? "") ?? 0n), 0n);

  const busy = save.isPending || remove.isPending;
  return (
    <>
      <form className="form" onSubmit={submit} noValidate>
        <div className="field">
          <label htmlFor={amountId}>Amount</label>
          <span className="amount-input">
            <span aria-hidden="true">RM</span>
            <input
              id={amountId}
              value={amount}
              onChange={(e) => setAmount(e.target.value)}
              inputMode="decimal"
              autoComplete="off"
              placeholder="0.00"
              // Not when changing one: the keyboard would cover what's there.
              autoFocus={!existing}
            />
          </span>
        </div>
        <label className="field">
          <span>What for</span>
          <input
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            maxLength={200}
            placeholder="Groceries, rent, petrol…"
          />
        </label>
        <div className="two">
          <div className="field">
            <label htmlFor={paidById}>Paid by</label>
            <select id={paidById} value={paidBy} onChange={(e) => setPaidBy(e.target.value)}>
              {group.members.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.id === me.id ? `${m.name} (you)` : m.name}
                </option>
              ))}
            </select>
          </div>
          <label className="field">
            <span>On</span>
            <input type="date" value={spentOn} onChange={(e) => setSpentOn(e.target.value)} />
          </label>
        </div>

        <fieldset className="field">
          <legend>Split</legend>
          <div className="segmented">
            {modes.map(({ mode: m, label }) => (
              <label key={m}>
                <input type="radio" name="mode" value={m} checked={mode === m} onChange={() => setMode(m)} />
                {label}
              </label>
            ))}
          </div>

          {mode === "equal" && (
            <>
              <ul className="plain">
                {group.members.map((m) => (
                  <li key={m.id}>
                    <label className="pick">
                      <input
                        type="checkbox"
                        checked={included.has(m.id)}
                        onChange={(e) => {
                          const next = new Set(included);
                          if (e.target.checked) {
                            next.add(m.id);
                          } else {
                            next.delete(m.id);
                          }
                          setIncluded(next);
                        }}
                      />
                      {m.name}
                    </label>
                  </li>
                ))}
              </ul>
              {total !== null && total > 0n && included.size > 0 && (
                <p className="hint">{eachOf(total, included.size)}</p>
              )}
            </>
          )}

          {mode === "shares" && (
            <>
              <ul className="plain">
                {group.members.map((m) => (
                  <li key={m.id}>
                    <label className="pick">
                      {m.name}
                      <input
                        className="small"
                        value={units[m.id] ?? "1"}
                        onChange={(e) => setUnits({ ...units, [m.id]: e.target.value })}
                        inputMode="numeric"
                        aria-label={`${m.name}'s shares`}
                      />
                    </label>
                  </li>
                ))}
              </ul>
              <p className="hint">Rent by room size, say: 2 for the big room, 1 for the others. 0 leaves someone out.</p>
            </>
          )}

          {mode === "exact" && (
            <>
              <ul className="plain">
                {group.members.map((m) => (
                  <li key={m.id}>
                    <label className="pick">
                      {m.name}
                      <input
                        className="small"
                        value={parts[m.id] ?? ""}
                        onChange={(e) => setParts({ ...parts, [m.id]: e.target.value })}
                        inputMode="decimal"
                        placeholder="0.00"
                        aria-label={`${m.name}'s part`}
                      />
                    </label>
                  </li>
                ))}
              </ul>
              {total !== null && total > 0n && (
                <p className="hint">
                  {partsSum === total
                    ? "The parts add up to the total."
                    : partsSum < total
                      ? `${rm(total - partsSum)} still to share out.`
                      : `${rm(partsSum - total)} more than the total.`}
                </p>
              )}
            </>
          )}
        </fieldset>

        <Problem>{problem || undefined}</Problem>
        <Problem error={save.error && !(existing && overtaken(save.error)) ? save.error : undefined} />
        <button className="primary big" disabled={busy}>
          {save.isPending ? "Saving…" : existing ? "Save the change" : "Save"}
        </button>
      </form>
      {existing && (
        <>
          <ConfirmDelete
            label="Delete this expense"
            question={`Delete “${existing.description}” for everyone? It comes off everyone's balance.`}
            pending={remove.isPending}
            disabled={busy}
            onDelete={() => remove.mutate(existing)}
          />
          <Problem error={remove.error && !overtaken(remove.error) ? remove.error : undefined} />
        </>
      )}
    </>
  );
}
