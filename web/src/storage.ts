// What this phone remembers, in localStorage: the groups opened on it, most
// recent first, and who you are in each. None of it is sent anywhere.

export type SavedGroup = { id: string; name: string; me?: string };

const KEY = "eranos.groups";
const MOST = 20;

function read(): SavedGroup[] {
  try {
    const list: unknown = JSON.parse(localStorage.getItem(KEY) ?? "[]");
    return Array.isArray(list)
      ? list.filter(
          (g): g is SavedGroup =>
            typeof g?.id === "string" && typeof g?.name === "string" && (g.me === undefined || typeof g.me === "string"),
        )
      : [];
  } catch {
    return [];
  }
}

function write(list: SavedGroup[]) {
  try {
    localStorage.setItem(KEY, JSON.stringify(list.slice(0, MOST)));
  } catch {
    // Storage is full or turned off: the app works, but won't remember.
  }
}

export function savedGroups(): SavedGroup[] {
  return read();
}

/** remember puts a group first in the list. me sets who you are in it,
 * null forgets that, and leaving it out keeps what was saved. */
export function remember(id: string, name: string, me?: string | null) {
  const list = read();
  const old = list.find((g) => g.id === id);
  const who = me === undefined ? old?.me : (me ?? undefined);
  write([{ id, name, ...(who ? { me: who } : {}) }, ...list.filter((g) => g.id !== id)]);
}

export function whoAmI(id: string): string | undefined {
  return read().find((g) => g.id === id)?.me;
}

export function forget(id: string) {
  write(read().filter((g) => g.id !== id));
}
