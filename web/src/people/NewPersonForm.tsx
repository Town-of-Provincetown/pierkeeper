import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField } from "../lib/apiCall";
import { useFormErrors } from "../lib/formErrors";
import { dollarsToCents } from "../lib/format";
import { Button } from "../ui/Button";
import { FormShell } from "../ui/FormShell";
import { TextField } from "../ui/TextField";

type AdminUser = components["schemas"]["AdminUser"];

const FIELD_IDS: Record<string, string> = {
  displayName: "np-name",
  phone: "np-phone",
  email: "np-email",
  limitCents: "np-limit",
};

/**
 * Add a person to the town with a phone number, an email, or both (POST /admin/people). The
 * person has no password and cannot sign in until an email is added. `embedded` renders a div
 * and saves from the button, for use inside another form (convention 19). `onCreated` gets the
 * new person and whether the email already had an account. `seed` prefills the phone or the email
 * the admin already typed. `hideAccount` hides "May buy on account" (the counter form does not
 * need it).
 */
export default function NewPersonForm({
  embedded,
  seed,
  hideAccount,
  onCreated,
  onCancel,
}: {
  embedded?: boolean;
  seed?: { email?: string; phone?: string };
  hideAccount?: boolean;
  onCreated: (person: AdminUser, existingAccount: boolean) => void;
  onCancel?: () => void;
}) {
  const flash = useFlash();
  const brand = useBrand();
  const fe = useFormErrors();
  const [name, setName] = useState("");
  const [phone, setPhone] = useState(seed?.phone ?? "");
  const [email, setEmail] = useState(seed?.email ?? "");
  const [onAccount, setOnAccount] = useState(false);
  const [limit, setLimit] = useState("");
  const [sendLink, setSendLink] = useState(true);
  const [duplicatePhone, setDuplicatePhone] = useState(false);
  const [existingId, setExistingId] = useState<string | null>(null); // a customer here has this email
  const [busy, setBusy] = useState(false);

  const focus = (field: string) => {
    const el = document.getElementById(FIELD_IDS[field] ?? "");
    el?.scrollIntoView?.({ block: "center" });
    el?.focus();
  };

  async function submit(e?: FormEvent, allowDuplicatePhone = false) {
    e?.preventDefault();
    fe.clearAll();
    setDuplicatePhone(false);
    setExistingId(null);
    const errs: Record<string, string> = {};
    if (!name.trim()) errs.displayName = "Enter the name of the person.";
    if (!phone.trim() && !email.trim()) errs.phone = "Enter a phone number or an email address.";
    let limitCents: number | undefined;
    if (onAccount && limit.trim()) {
      limitCents = dollarsToCents(limit.trim());
      if (!Number.isFinite(limitCents) || limitCents < 0) errs.limitCents = "Enter an amount in dollars, for example 500.";
    }
    if (Object.keys(errs).length > 0) {
      for (const [k, v] of Object.entries(errs)) fe.setFieldError(k, v);
      flash.error("Please fix the highlighted fields.");
      focus(["displayName", "phone", "limitCents"].find((k) => k in errs) ?? "displayName");
      return;
    }
    setBusy(true);
    const typedEmail = email.trim();
    const res = await apiCall(
      () =>
        api.POST("/admin/people", {
          body: {
            displayName: name.trim(),
            ...(phone.trim() ? { phone: phone.trim() } : {}),
            ...(typedEmail ? { email: typedEmail, sendSetPasswordLink: sendLink } : {}),
            ...(onAccount ? { accountAllowed: true, ...(limitCents !== undefined ? { accountLimitCents: limitCents } : {}) } : {}),
            ...(allowDuplicatePhone ? { allowDuplicatePhone: true } : {}),
          },
        }),
      {
        flash,
        onError: (status, body) => {
          const field = serverField(body);
          const message = (body as { message?: string } | undefined)?.message;
          if (field && FIELD_IDS[field] && message) {
            fe.setFieldError(field, message);
            if (status === 409 && field === "phone") setDuplicatePhone(true);
            const existing = (body as { existingPersonId?: unknown } | undefined)?.existingPersonId;
            if (status === 409 && field === "email" && typeof existing === "string") setExistingId(existing);
            focus(field);
            return true; // an inline error reads clearer than a flash
          }
          return false;
        },
      },
    );
    setBusy(false);
    const out = res.data;
    if (!res.response.ok || !out || !out.person) return;
    const shown = out.person.displayName || name.trim();
    flash.success(
      out.existingAccount ? "This email already has an account. We added it to your town." : `Added ${shown}.`,
    );
    onCreated(out.person, out.existingAccount);
  }

  return (
    <FormShell embedded={embedded} onSubmit={(e) => void submit(e)} className="rounded-xl border bg-white p-5">
      <TextField
        label="Name"
        id="np-name"
        value={name}
        onChange={(e) => { fe.clearField("displayName"); setName(e.target.value); }}
        error={fe.errors.displayName}
      />
      <TextField
        label="Phone"
        id="np-phone"
        type="tel"
        autoComplete="off"
        placeholder="508-555-0142"
        value={phone}
        onChange={(e) => { fe.clearField("phone"); setDuplicatePhone(false); setPhone(e.target.value); }}
        error={fe.errors.phone}
      />
      {duplicatePhone && (
        <div className="-mt-2 mb-4">
          <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void submit(undefined, true)}>
            Add anyway
          </Button>
        </div>
      )}
      <TextField
        label="Email"
        id="np-email"
        inputMode="email"
        autoComplete="off"
        value={email}
        onChange={(e) => { fe.clearField("email"); setExistingId(null); setEmail(e.target.value); }}
        error={fe.errors.email}
      />
      {existingId && (
        <p className="-mt-2 mb-4 text-sm">
          <Link to={`/console/users/${existingId}`} className="font-medium underline">Open the page of this person</Link>
        </p>
      )}
      {email.trim() && (
        <label className="mb-4 flex items-center gap-2 text-sm text-slate-700">
          <input type="checkbox" checked={sendLink} onChange={(e) => setSendLink(e.target.checked)} />
          Send a link to set a password
        </label>
      )}
      {!hideAccount && (
        <label className="mb-4 flex items-center gap-2 text-sm text-slate-700">
          <input type="checkbox" checked={onAccount} onChange={(e) => setOnAccount(e.target.checked)} />
          May buy on account
        </label>
      )}
      {onAccount && !hideAccount && (
        <TextField
          label="Account limit (dollars, optional)"
          id="np-limit"
          inputMode="decimal"
          placeholder="No limit"
          value={limit}
          onChange={(e) => { fe.clearField("limitCents"); setLimit(e.target.value); }}
          error={fe.errors.limitCents}
        />
      )}
      <div className="flex gap-2">
        <Button
          type={embedded ? "button" : "submit"}
          onClick={embedded ? () => void submit() : undefined}
          disabled={busy}
          style={{ background: brand }}
        >
          {busy ? "Adding…" : "Add person"}
        </Button>
        {onCancel && (
          <Button type="button" variant="secondary" onClick={onCancel} disabled={busy}>
            Cancel
          </Button>
        )}
      </div>
    </FormShell>
  );
}
