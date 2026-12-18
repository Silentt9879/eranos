import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, type Group, type Member } from "./api";
import { Problem, Sheet, TopBar } from "./ui";

/** AddPerson adds someone to the group by name. */
export function AddPerson({
  group,
  onAdded,
  label = "Add someone",
  button = "Add",
}: {
  group: Group;
  onAdded?: (m: Member) => void;
  label?: string;
  button?: string;
}) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const add = useMutation({
    mutationFn: (n: string) => api.addMember(group.id, n),
    onSuccess: async (m) => {
      setName("");
      await qc.invalidateQueries({ queryKey: ["group", group.id] });
      onAdded?.(m);
    },
  });
  return (
    <form
      className="form"
      onSubmit={(e) => {
        e.preventDefault();
        if (name.trim()) {
          add.mutate(name.trim());
        }
      }}
    >
      <div className="inline-form">
        <label className="field">
          <span>{label}</span>
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={40} />
        </label>
        <button className="secondary" disabled={add.isPending || !name.trim()}>
          {add.isPending ? "Adding…" : button}
        </button>
      </div>
      <Problem error={add.error} />
    </form>
  );
}

/** WhoAreYou asks who's holding the phone, the first time a link is opened
 * on it. There are no accounts: the choice is kept on the phone. */
export function WhoAreYou({ group, onChoose }: { group: Group; onChoose: (id: string) => void }) {
  return (
    <main className="page">
      <TopBar />
      <h1 className="group-name">{group.name}</h1>
      {group.members.length > 0 && (
        <section className="card pad" aria-labelledby="who">
          <h2 id="who" className="question">
            Who are you?
          </h2>
          <ul className="choices">
            {group.members.map((m) => (
              <li key={m.id}>
                <button className="choice" onClick={() => onChoose(m.id)}>
                  {m.name}
                </button>
              </li>
            ))}
          </ul>
          <p className="hint">This phone will remember, and you can change it later.</p>
        </section>
      )}
      <section className="card pad" aria-labelledby="join">
        <h2 id="join" className="question">
          {group.members.length > 0 ? "Not on the list?" : "Join the group"}
        </h2>
        <AddPerson group={group} label="Your name" button="Join" onAdded={(m) => onChoose(m.id)} />
      </section>
    </main>
  );
}

/** ShareLink shows the group's link, to send to the people in it. */
export function ShareLink({ group, onClose }: { group: Group; onClose: () => void }) {
  const url = `${window.location.origin}/g/${group.id}`;
  const input = useRef<HTMLTextAreaElement>(null);
  const [copied, setCopied] = useState(false);
  const canShare = typeof navigator.share === "function";

  async function copy() {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
    } catch {
      // No clipboard over plain HTTP: select the link to copy by hand.
      input.current?.select();
    }
  }

  return (
    <Sheet title="Invite people" onClose={onClose}>
      <p>
        Send this link to the people in {group.name}. Anyone with it can see the group and add to it, so send it to
        them alone.
      </p>
      <textarea
        ref={input}
        className="link-box"
        readOnly
        rows={2}
        value={url}
        aria-label="The group's link"
        onFocus={(e) => e.currentTarget.select()}
      />
      <div className="actions">
        {canShare && (
          <button
            className="primary"
            onClick={() => navigator.share({ title: group.name, url }).catch(() => undefined)}
          >
            Share…
          </button>
        )}
        <button className={canShare ? "secondary" : "primary"} onClick={copy}>
          {copied ? "Copied" : "Copy the link"}
        </button>
      </div>
    </Sheet>
  );
}
