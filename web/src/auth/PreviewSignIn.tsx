import { useState } from "react";
import type { components } from "@harbor/core";
import { useAuth } from "./AuthProvider";
import { Notice } from "./ui";
import { Button } from "../ui/Button";

export type PreviewRole = components["schemas"]["PreviewSignInRequest"]["role"];
type Choice = "visitor" | PreviewRole;

// The role words are those of docs/design-system/information-architecture.md, section 3.
const CHOICES: { choice: Choice; label: string; hint: string }[] = [
  { choice: "visitor", label: "Visitor", hint: "Not signed in. Sees the public pages." },
  { choice: "customer", label: "Customer", hint: "A person with an account and a vessel in Provincetown." },
  { choice: "admin", label: "Admin", hint: "Harbor staff of Provincetown." },
  { choice: "superuser", label: "Superuser", hint: "Can manage every town and the platform console." },
];

/** The sign-in choices of a pull request preview. No choice needs a password. */
export function PreviewSignIn({ onDone, onBusyChange }: { onDone: (choice: Choice) => Promise<void>; onBusyChange: (busy: boolean) => void }) {
  const { previewSignIn, logout } = useAuth();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function choose(choice: Choice) {
    setBusy(true);
    onBusyChange(true);
    setError("");
    try {
      if (choice === "visitor") await logout();
      else if (!(await previewSignIn(choice)).ok) throw new Error("refused");
      await onDone(choice);
    } catch {
      setError("The preview could not sign you in. Try again.");
    } finally {
      setBusy(false);
      onBusyChange(false);
    }
  }

  return (
    <section aria-label="Preview sign-in">
      <Notice>This is a preview with demo data. Choose who you want to be.</Notice>
      {error && <div role="alert"><Notice kind="error">{error}</Notice></div>}
      <ul className="space-y-2">
        {CHOICES.map(({ choice, label, hint }) => (
          <li key={choice}>
            <Button type="button" variant="secondary" disabled={busy} onClick={() => void choose(choice)}
              className="w-full border-tideline-line bg-tideline-paper/80 text-left hover:bg-tideline-paper focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50">
              <span className="block font-medium text-tideline-abyss">{label}</span>
              <span className="block text-sm text-tideline-slate">{hint}</span>
            </Button>
          </li>
        ))}
      </ul>
      {busy && <p role="status" className="mt-3 text-sm text-tideline-slate">Opening the preview…</p>}
    </section>
  );
}
