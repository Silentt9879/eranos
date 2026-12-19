import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type FormEvent } from "react";
import { api, Draft, type Group, type Member, type NewPayment, type Payment, type Transfer } from "./api";
import { day, today } from "./dates";
import { fromAPI, parse, rm, toAPI } from "./money";
import { ConfirmDelete, Problem, Sheet } from "./ui";

/** title says who paid whom: "You paid Mei", "Ali paid you". */
function title(group: Group, me: Member, from: string, to: string) {
  const name = (id: string) => (id === me.id ? "you" : (group.members.find((m) => m.id === id)?.name ?? "someone"));
  const payer = name(from);
  return `${payer.charAt(0).toUpperCase()}${payer.slice(1)} paid ${name(to)}`;
}

/** RecordPayment records money one person paid another, starting from a
 * suggested payment. The amount can be changed, for paying part of it. */
export function RecordPayment({
  group,
  me,
  transfer,
  onClose,
}: {
  group: Group;
  me: Member;
  transfer: Transfer;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [draft] = useState(() => new Draft());
  const [amount, setAmount] = useState(() => toAPI(fromAPI(transfer.amount)));
  const [paidOn, setPaidOn] = useState(() => today());
  const [problem, setProblem] = useState("");
  const amountId = useId();

  const save = useMutation({
    mutationFn: (p: NewPayment) => api.addPayment(group.id, p, draft.keyFor(p)),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["group", group.id] });
      onClose();
    },
  });

  function submit(e: FormEvent) {
    e.preventDefault();
    const v = parse(amount);
    if (v === null || v <= 0n) {
      setProblem("Enter the amount, like 12.50.");
      return;
    }
    setProblem("");
    save.mutate({ from: transfer.from, to: transfer.to, amount: toAPI(v), paidOn: paidOn || today() });
  }

  return (
    <Sheet title={title(group, me, transfer.from, transfer.to)} onClose={onClose}>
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
            />
          </span>
        </div>
        <label className="field">
          <span>On</span>
          <input type="date" value={paidOn} onChange={(e) => setPaidOn(e.target.value)} />
        </label>
        <p className="hint">Record it once the money has changed hands. Eranos doesn't move money itself.</p>
        <Problem>{problem || undefined}</Problem>
        <Problem error={save.error} />
        <button className="primary big" disabled={save.isPending}>
          {save.isPending ? "Saving…" : "Record the payment"}
        </button>
      </form>
    </Sheet>
  );
}

/** PaymentDetails shows a payment already recorded. A payment is never
 * changed: one recorded by mistake is deleted, and the right one recorded. */
export function PaymentDetails({
  group,
  me,
  payment,
  onClose,
}: {
  group: Group;
  me: Member;
  payment: Payment;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const remove = useMutation({
    mutationFn: (p: Payment) => api.deletePayment(group.id, p),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["group", group.id] });
      onClose();
    },
  });
  const amount = rm(fromAPI(payment.amount));

  return (
    <Sheet title={title(group, me, payment.from, payment.to)} onClose={onClose}>
      <div className="form">
        <div>
          <p className="hero-amount">{amount}</p>
          <p className="meta">{day(payment.paidOn)}</p>
        </div>
        <p className="hint">If it's wrong, delete it, then record the right one.</p>
        <ConfirmDelete
          label="Delete this payment"
          question={`Delete this payment of ${amount} for everyone? It comes off everyone's balance.`}
          pending={remove.isPending}
          onDelete={() => remove.mutate(payment)}
        />
        <Problem error={remove.error} />
      </div>
    </Sheet>
  );
}
