import { useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField } from "../lib/apiCall";
import { useFormErrors } from "../lib/formErrors";
import { Button } from "../ui/Button";
import { FormShell } from "../ui/FormShell";
import { TextField } from "../ui/TextField";

type AdminUser = components["schemas"]["AdminUser"];

/**
 * Add an email to a person who has none (PUT /admin/users/{id}/contact). The server sends the
 * person one link to set a password. `embedded` renders a div and saves from the button, for
 * use inside another form (convention 19). `onAdded` gets the updated person.
 */
export default function AddEmailForm({
  userId,
  embedded,
  idPrefix = "add-email",
  tideline = false,
  onAdded,
}: {
  userId: string;
  embedded?: boolean;
  idPrefix?: string;
  tideline?: boolean;
  onAdded: (person: AdminUser) => void;
}) {
  const flash = useFlash();
  const brand = useBrand();
  const fe = useFormErrors();
  const [email, setEmail] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    fe.clearAll();
    const typed = email.trim();
    if (!typed) {
      fe.setFieldError("email", "Enter an email address, for example name@example.com.");
      document.getElementById(`${idPrefix}-${userId}`)?.focus();
      return;
    }
    setBusy(true);
    const res = await apiCall(
      () => api.PUT("/admin/users/{id}/contact", { params: { path: { id: userId } }, body: { email: typed } }),
      {
        flash,
        onError: (_status, body) => {
          const message = (body as { message?: string } | undefined)?.message;
          if (serverField(body) === "email" && message) {
            fe.setFieldError("email", message);
            document.getElementById(`${idPrefix}-${userId}`)?.focus();
            return true;
          }
          return false;
        },
      },
    );
    setBusy(false);
    if (!res.response.ok || !res.data) return;
    flash.success(`Email added. A link to set a password was sent to ${res.data.email}.`);
    onAdded(res.data);
  }

  return (
    <FormShell embedded={embedded} onSubmit={(e) => void submit(e)}>
      <TextField
        label="Email"
        id={`${idPrefix}-${userId}`}
        inputMode="email"
        autoComplete="off"
        value={email}
        onChange={(e) => { fe.clearField("email"); setEmail(e.target.value); }}
        error={fe.errors.email}
      />
      {tideline ? (
        <button
          type={embedded ? "button" : "submit"}
          onClick={embedded ? () => void submit() : undefined}
          disabled={busy}
          className="inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-3.5 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none"
        >
          {busy ? "Adding…" : "Add email"}
        </button>
      ) : (
        <Button
          type={embedded ? "button" : "submit"}
          onClick={embedded ? () => void submit() : undefined}
          disabled={busy}
          style={{ background: brand }}
        >
          {busy ? "Adding…" : "Add email"}
        </Button>
      )}
    </FormShell>
  );
}
