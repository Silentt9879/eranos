import { useEffect, useMemo, useState } from "react";
import { AddExpense } from "./AddExpense";
import { ApiError, type Balances, type Expense, type Group, type Member, type Payment, type Transfer } from "./api";
import { day } from "./dates";
import { abs, fromAPI, rm } from "./money";
import { AddPerson, ShareLink, WhoAreYou } from "./People";
import { RecordPayment } from "./RecordPayment";
import { Link } from "./router";
import { forget, remember, whoAmI } from "./storage";
import { Problem, TopBar, useBalances, useExpenses, useGroup, usePayments } from "./ui";

export function GroupPage({ id }: { id: string }) {
  const group = useGroup(id);
  const [me, setMe] = useState(() => whoAmI(id));
  const name = group.data?.name;

  useEffect(() => {
    if (name) {
      remember(id, name);
      document.title = `${name} · Eranos`;
    }
    return () => {
      document.title = "Eranos";
    };
  }, [id, name]);

  const missing = group.error instanceof ApiError && group.error.status === 404;
  useEffect(() => {
    if (missing) {
      forget(id);
    }
  }, [id, missing]);

  if (group.isPending) {
    return (
      <main className="page" aria-busy="true">
        <TopBar />
        <p className="meta">Opening the group…</p>
      </main>
    );
  }
  if (missing) {
    return (
      <main className="page">
        <TopBar />
        <h1 className="group-name">This link doesn't lead to a group</h1>
        <p>Check you have the whole link, or ask for it again.</p>
        <Link to="/">Start a group of your own</Link>
      </main>
    );
  }
  if (group.error) {
    return (
      <main className="page">
        <TopBar />
        <Problem error={group.error} />
        <button className="secondary" onClick={() => group.refetch()}>
          Try again
        </button>
      </main>
    );
  }

  const g = group.data;
  const iAm = g.members.find((m) => m.id === me);
  const choose = (memberId: string | null) => {
    remember(id, g.name, memberId);
    setMe(memberId ?? undefined);
  };
  if (!iAm) {
    return <WhoAreYou group={g} onChoose={choose} />;
  }
  return <Tab group={g} me={iAm} onSwitch={() => choose(null)} />;
}

type Sheet = { kind: "expense" } | { kind: "payment"; transfer: Transfer } | { kind: "share" };

function Tab({ group, me, onSwitch }: { group: Group; me: Member; onSwitch: () => void }) {
  const balances = useBalances(group.id);
  const expenses = useExpenses(group.id);
  const payments = usePayments(group.id);
  // A group just made opens with its link, ready to send.
  const [sheet, setSheet] = useState<Sheet | null>(() =>
    (window.history.state as { created?: boolean } | null)?.created ? { kind: "share" } : null,
  );
  const close = () => {
    setSheet(null);
    window.history.replaceState(null, "");
  };

  const names = useMemo(() => new Map(group.members.map((m) => [m.id, m.name])), [group.members]);
  const who = (id: string) => (id === me.id ? "you" : (names.get(id) ?? "someone"));
  const Who = (id: string) => (id === me.id ? "You" : (names.get(id) ?? "Someone"));

  return (
    <main className="page">
      <TopBar>
        <button className="secondary" onClick={() => setSheet({ kind: "share" })}>
          Invite
        </button>
      </TopBar>
      <div>
        <h1 className="group-name">{group.name}</h1>
        <p className="meta">
          You're {me.name}.{" "}
          <button className="text-button" onClick={onSwitch}>
            Not {me.name}?
          </button>
        </p>
      </div>

      {balances.data ? (
        <Standing
          balances={balances.data}
          me={me}
          who={who}
          Who={Who}
          onRecord={(transfer) => setSheet({ kind: "payment", transfer })}
        />
      ) : (
        <section className="card pad">
          {balances.error ? <Problem error={balances.error} /> : <p className="meta">Working out who owes whom…</p>}
        </section>
      )}

      <Activity expenses={expenses.data} payments={payments.data} me={me} who={who} Who={Who} />
      {(expenses.error || payments.error) && <Problem error={expenses.error ?? payments.error} />}

      <section aria-labelledby="people">
        <h2 id="people">People</h2>
        <div className="card pad form">
          <p>{group.members.map((m) => (m.id === me.id ? `${m.name} (you)` : m.name)).join(", ")}</p>
          <AddPerson group={group} />
        </div>
      </section>

      <div className="dock">
        <button className="primary big" onClick={() => setSheet({ kind: "expense" })}>
          Add an expense
        </button>
      </div>

      {sheet?.kind === "expense" && <AddExpense group={group} me={me} onClose={close} />}
      {sheet?.kind === "payment" && <RecordPayment group={group} me={me} transfer={sheet.transfer} onClose={close} />}
      {sheet?.kind === "share" && <ShareLink group={group} onClose={close} />}
    </main>
  );
}

type Names = { who: (id: string) => string; Who: (id: string) => string };

/** Standing is where you stand, the payments that would settle up, and
 * everyone's balance. */
function Standing({
  balances,
  me,
  who,
  Who,
  onRecord,
}: Names & { balances: Balances; me: Member; onRecord: (t: Transfer) => void }) {
  const mine = fromAPI(balances.balances.find((b) => b.member === me.id)?.amount ?? "0");
  const yours = balances.settleUp.filter((t) => t.from === me.id || t.to === me.id);
  const others = balances.settleUp.filter((t) => t.from !== me.id && t.to !== me.id);

  return (
    <>
      <section className="card pad hero" aria-labelledby="standing">
        <h2 id="standing">Your balance</h2>
        <p className={`hero-amount ${mine < 0n ? "owe" : mine > 0n ? "owed" : ""}`}>
          {mine < 0n ? `You owe ${rm(-mine)}` : mine > 0n ? `You're owed ${rm(mine)}` : "You're all square"}
        </p>
        {yours.length > 0 && (
          <ul className="plain stack">
            {yours.map((t) => (
              <li key={`${t.from}-${t.to}`} className="transfer">
                <span>
                  {t.from === me.id
                    ? `Pay ${who(t.to)} ${rm(fromAPI(t.amount))}`
                    : `${Who(t.from)} pays you ${rm(fromAPI(t.amount))}`}
                </span>
                <button className="secondary" onClick={() => onRecord(t)}>
                  {t.from === me.id ? "I've paid" : "They've paid"}
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>

      {others.length > 0 && (
        <section aria-labelledby="settle">
          <h2 id="settle">Still to settle</h2>
          <ul className="card list">
            {others.map((t) => (
              <li key={`${t.from}-${t.to}`} className="row">
                <span>
                  {Who(t.from)} pays {who(t.to)} {rm(fromAPI(t.amount))}
                </span>
                <button className="secondary" onClick={() => onRecord(t)}>
                  Paid
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section aria-labelledby="everyone">
        <h2 id="everyone">Everyone</h2>
        <ul className="card list">
          {balances.balances.map((b) => {
            const v = fromAPI(b.amount);
            return (
              <li key={b.member} className="row">
                <span>{Who(b.member)}</span>
                <span className={`amount ${v < 0n ? "owe" : v > 0n ? "owed" : "meta"}`}>
                  {v < 0n
                    ? `${b.member === me.id ? "owe" : "owes"} ${rm(abs(v))}`
                    : v > 0n
                      ? `${b.member === me.id ? "are" : "is"} owed ${rm(v)}`
                      : "square"}
                </span>
              </li>
            );
          })}
        </ul>
      </section>
    </>
  );
}

type Item = { kind: "expense"; date: string; at: string; expense: Expense } | { kind: "payment"; date: string; at: string; payment: Payment };

/** Activity is every expense and payment, newest first. */
function Activity({
  expenses,
  payments,
  me,
  who,
  Who,
}: Names & { expenses?: Expense[]; payments?: Payment[]; me: Member }) {
  if (!expenses || !payments) {
    return null;
  }
  const items: Item[] = [
    ...expenses.map((e): Item => ({ kind: "expense", date: e.spentOn, at: e.createdAt, expense: e })),
    ...payments.map((p): Item => ({ kind: "payment", date: p.paidOn, at: p.createdAt, payment: p })),
  ].sort((a, b) => b.date.localeCompare(a.date) || b.at.localeCompare(a.at));

  return (
    <section aria-labelledby="activity">
      <h2 id="activity">Activity</h2>
      {items.length === 0 ? (
        <p className="card pad meta">Nothing yet. Add the first expense: the electricity bill, say.</p>
      ) : (
        <ul className="card list">
          {items.map((item) =>
            item.kind === "expense" ? (
              <ExpenseRow key={item.expense.id} expense={item.expense} me={me} Who={Who} />
            ) : (
              <li key={item.payment.id} className="row">
                <div>
                  <p className="what">
                    {Who(item.payment.from)} paid {who(item.payment.to)}
                  </p>
                  <p className="meta">{day(item.payment.paidOn)}</p>
                </div>
                <span className="amount">{rm(fromAPI(item.payment.amount))}</span>
              </li>
            ),
          )}
        </ul>
      )}
    </section>
  );
}

function ExpenseRow({ expense: e, me, Who }: { expense: Expense; me: Member; Who: (id: string) => string }) {
  const amount = fromAPI(e.amount);
  const share = e.shares.filter((s) => s.member === me.id).reduce((sum, s) => sum + fromAPI(s.amount), 0n);
  let mine: { text: string; tone: string };
  if (e.paidBy === me.id) {
    const lent = amount - share;
    mine = lent > 0n ? { text: `you lent ${rm(lent)}`, tone: "owed" } : { text: "just you", tone: "meta" };
  } else {
    mine = share > 0n ? { text: `your share ${rm(share)}`, tone: "owe" } : { text: "not in it", tone: "meta" };
  }
  return (
    <li className="row">
      <div>
        <p className="what">{e.description}</p>
        <p className="meta">
          {day(e.spentOn)} · {Who(e.paidBy)} paid {rm(amount)}
        </p>
      </div>
      <span className={`amount small-text ${mine.tone}`}>{mine.text}</span>
    </li>
  );
}
