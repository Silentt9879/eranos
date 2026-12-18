import { GroupPage } from "./GroupPage";
import { Home } from "./Home";
import { Link, usePath } from "./router";
import { TopBar } from "./ui";

export function App() {
  const path = usePath();
  if (path === "/") {
    return <Home />;
  }
  const id = groupID(path);
  if (id) {
    // A new key for each group, so nothing carries over between them.
    return <GroupPage key={id} id={id} />;
  }
  return (
    <main className="page">
      <TopBar />
      <h1 className="group-name">There's no page here</h1>
      <Link to="/">Go to the start</Link>
    </main>
  );
}

function groupID(path: string): string | null {
  const m = /^\/g\/([^/]+)$/.exec(path);
  if (!m?.[1]) {
    return null;
  }
  try {
    return decodeURIComponent(m[1]);
  } catch {
    return null;
  }
}
