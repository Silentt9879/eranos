// Pieces the pages share.
import { useQuery } from "@tanstack/react-query";
import { useEffect, useId, useRef, type ReactNode } from "react";
import { api, say } from "./api";
import { Link } from "./router";

// Every query about a group starts with ["group", id], so invalidating
// that key refreshes all of them after a change.
export const useGroup = (id: string) => useQuery({ queryKey: ["group", id], queryFn: () => api.group(id) });
export const useBalances = (id: string) =>
  useQuery({ queryKey: ["group", id, "balances"], queryFn: () => api.balances(id) });
export const useExpenses = (id: string) =>
  useQuery({ queryKey: ["group", id, "expenses"], queryFn: () => api.expenses(id) });
export const usePayments = (id: string) =>
  useQuery({ queryKey: ["group", id, "payments"], queryFn: () => api.payments(id) });

/** Sheet is a dialog that rises from the bottom of a phone's screen. As a
 * modal dialog, it keeps focus inside it, and Esc closes it. */
export function Sheet({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog || dialog.open) {
      return;
    }
    if (typeof dialog.showModal === "function") {
      dialog.showModal();
    } else {
      dialog.setAttribute("open", "");
    }
  }, []);
  return (
    <dialog
      ref={ref}
      className="sheet"
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClick={(e) => {
        // A tap on the backdrop, outside the sheet's content.
        if (e.target === e.currentTarget) {
          onClose();
        }
      }}
    >
      <div className="sheet-inner">
        <div className="sheet-head">
          <h2 id={titleId}>{title}</h2>
          <button type="button" className="close" aria-label="Close" onClick={onClose}>
            ×
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}

/** Problem shows what went wrong, and screen readers announce it. */
export function Problem({ error, children }: { error?: unknown; children?: ReactNode }) {
  if (!error && !children) {
    return null;
  }
  return (
    <p className="problem" role="alert">
      {children ?? say(error)}
    </p>
  );
}

export function TopBar({ children }: { children?: ReactNode }) {
  return (
    <header className="topbar">
      <Link to="/" className="brand">
        Eranos
      </Link>
      {children}
    </header>
  );
}
