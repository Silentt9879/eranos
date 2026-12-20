import { useMutation } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { api } from "./api";
import { makeExample } from "./example";
import { Link, navigate } from "./router";
import { remember, savedGroups } from "./storage";
import { Problem } from "./ui";

export function Home() {
  const [saved] = useState(savedGroups);
  return (
    <main className="page">
      <header className="masthead">
        <h1 className="brand">Eranos</h1>
        <p className="lede">Share costs with housemates or friends, and always know who owes whom.</p>
      </header>
      {saved.length > 0 && (
        <section aria-labelledby="your-groups">
          <h2 id="your-groups">Your groups</h2>
          <ul className="card list">
            {saved.map((g) => (
              <li key={g.id}>
                <Link to={`/g/${g.id}`} className="row link-row">
                  <span>{g.name}</span>
                  <span aria-hidden="true">›</span>
                </Link>
              </li>
            ))}
          </ul>
        </section>
      )}
      <Example />
      <NewGroup />
    </main>
  );
}

/** Example opens an example house, for anyone just looking around. */
function Example() {
  const open = useMutation({
    mutationFn: () => makeExample(),
    onSuccess: ({ group, me }) => {
      remember(group.id, group.name, me);
      navigate(`/g/${group.id}`);
    },
  });
  return (
    <section aria-labelledby="look" className="card pad">
      <h2 id="look">Just looking?</h2>
      <p>Open an example house of three, with a month of bills, as Jay. It's a group of your own, so change anything.</p>
      <Problem error={open.error} />
      <button type="button" className="secondary" disabled={open.isPending} onClick={() => open.mutate()}>
        {open.isPending ? "Opening it…" : "Try an example house"}
      </button>
    </section>
  );
}

function NewGroup() {
  const [name, setName] = useState("");
  const [you, setYou] = useState("");
  const [others, setOthers] = useState(["", ""]);
  const [problem, setProblem] = useState("");

  const create = useMutation({
    mutationFn: (members: string[]) => api.createGroup(name.trim(), members),
    onSuccess: (g) => {
      const me = g.members.find((m) => m.name.toLocaleLowerCase() === you.trim().toLocaleLowerCase());
      remember(g.id, g.name, me?.id ?? null);
      navigate(`/g/${g.id}`, { created: true });
    },
  });

  function submit(e: FormEvent) {
    e.preventDefault();
    const members = [you, ...others].map((s) => s.trim()).filter(Boolean);
    const seen = new Set<string>();
    for (const m of members) {
      const key = m.toLocaleLowerCase();
      if (seen.has(key)) {
        return setProblem(`${m} is on the list twice.`);
      }
      seen.add(key);
    }
    if (!name.trim()) {
      return setProblem("Give the group a name.");
    }
    if (!you.trim()) {
      return setProblem("Say who you are.");
    }
    setProblem("");
    create.mutate(members);
  }

  return (
    <section aria-labelledby="start">
      <h2 id="start">Start a group</h2>
      <form className="card pad form" onSubmit={submit} noValidate>
        <label className="field">
          <span>The group's name</span>
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={60} placeholder="Sri Petaling house" />
        </label>
        <label className="field">
          <span>Your name</span>
          <input value={you} onChange={(e) => setYou(e.target.value)} maxLength={40} autoComplete="given-name" />
        </label>
        <fieldset className="field">
          <legend>Who else is in it?</legend>
          <ul className="plain stack">
            {others.map((other, i) => (
              <li key={i} className="with-remove">
                <input
                  value={other}
                  onChange={(e) => setOthers(others.map((o, j) => (j === i ? e.target.value : o)))}
                  maxLength={40}
                  aria-label={`Person ${i + 2}`}
                />
                <button
                  type="button"
                  className="close"
                  aria-label={`Remove person ${i + 2}`}
                  onClick={() => setOthers(others.filter((_, j) => j !== i))}
                >
                  ×
                </button>
              </li>
            ))}
          </ul>
          <button type="button" className="text-button" onClick={() => setOthers([...others, ""])}>
            Add someone
          </button>
          <p className="hint">You can add people later too, or they can add themselves.</p>
        </fieldset>
        <Problem>{problem || undefined}</Problem>
        <Problem error={create.error} />
        <button className="primary big" disabled={create.isPending}>
          {create.isPending ? "Starting…" : "Start the group"}
        </button>
        <p className="hint">
          You'll get a link to send them. Anyone with the link can see the group and add to it: there are no accounts.
        </p>
      </form>
    </section>
  );
}
