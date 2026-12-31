import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { FACTOR_KIND_LABEL } from "../auth/factorKinds";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { Button } from "../ui/Button";
import { TextField } from "../ui/TextField";
import { RecentCheck } from "./RecentCheck";
import { beginPasskeySetup, createPasskey, passkeysSupported } from "../auth/passkey";

type Status = components["schemas"]["TwoFactorStatus"];
type Factor = components["schemas"]["Factor"];
type TotpSetup = components["schemas"]["TotpSetup"];
type ApiError = { message?: string; field?: string } | undefined;

// An action that needs a recent check. When the server answers 403 with field recentCheck,
// the card asks the person to confirm it is them, then runs the action again (convention 25).
type Pending = { run: () => Promise<void>; what: string };

const KIND_LABEL = FACTOR_KIND_LABEL;

function when(iso?: string | null) {
  return iso ? new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : null;
}

// TwoFactorCard is the Two-factor sign-in section of My profile (#632): the factors of the person,
// adding a passkey (#633), an authenticator app or email codes, removing a factor, and recovery codes.
export function TwoFactorCard({ onStatus }: { onStatus?: (s: Status) => void } = {}) {
  const flash = useFlash();
  const [status, setStatus] = useState<Status | null>(null);
  // The two-factor step of the layout (#634) follows each new status of the card.
  const onStatusRef = useRef(onStatus);
  onStatusRef.current = onStatus;
  useEffect(() => {
    if (status) onStatusRef.current?.(status);
  }, [status]);
  const [loadError, setLoadError] = useState(false);
  const [pending, setPending] = useState<Pending | null>(null);
  const [mode, setMode] = useState<"idle" | "totp" | "email" | "passkey">("idle");
  const [passkeyLabel, setPasskeyLabel] = useState("");
  const [totp, setTotp] = useState<TotpSetup | null>(null);
  const [emailSentTo, setEmailSentTo] = useState<string | null>(null);
  const [codes, setCodes] = useState<string[] | null>(null);
  const [confirmRemove, setConfirmRemove] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoadError(false);
    const { data, response } = await api.GET("/me/two-factor");
    if (response.ok && data) setStatus(data);
    else setLoadError(true);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  // guarded runs a change. A refusal for a missing recent check opens the check step.
  async function guarded(what: string, call: () => Promise<{ response: Response; error?: ApiError }>, onOk: () => void | Promise<void>) {
    const run = async () => {
      setBusy(true);
      setFormError(null);
      const { response, error } = await call();
      setBusy(false);
      if (response.status === 403 && error?.field === "recentCheck") {
        setPending({ run, what });
        return;
      }
      if (!response.ok) {
        setFormError(error?.message ?? "That did not work. Try again.");
        return;
      }
      await onOk();
    };
    await run();
  }

  async function startTotp() {
    await guarded("add an authenticator app", async () => {
      const r = await api.POST("/me/two-factor/totp/setup");
      if (r.response.ok && r.data) setTotp(r.data);
      return { response: r.response, error: r.error as ApiError };
    }, () => {
      setMode("totp");
    });
  }

  async function startEmail() {
    await guarded("turn on email codes", async () => {
      const r = await api.POST("/me/two-factor/email/setup");
      if (r.response.ok && r.data) setEmailSentTo(r.data.maskedEmail);
      return { response: r.response, error: r.error as ApiError };
    }, () => {
      setMode("email");
    });
  }

  // addPasskey asks the server for the options, runs the browser step, and saves the passkey.
  // Without a recent check, the card asks the person to confirm it is them. Then the form shows
  // again: the browser needs a new click to make a passkey.
  async function addPasskey(): Promise<string | null> {
    setBusy(true);
    setFormError(null);
    const begin = await beginPasskeySetup();
    if (begin.status === 403 && begin.field === "recentCheck") {
      setBusy(false);
      setPending({ what: "add a passkey", run: async () => {} });
      return null;
    }
    if (!begin.ok || !begin.data) {
      setBusy(false);
      return begin.message ?? "We could not start the passkey setup. Try again.";
    }
    const r = await createPasskey(begin.data.options, passkeyLabel);
    setBusy(false);
    if (!r.ok || !r.data) return r.message ?? "The passkey was not added. Try again.";
    setStatus(r.data.status);
    if (r.data.recoveryCodes) setCodes(r.data.recoveryCodes);
    closeSetup();
    flash.success("Passkey added. Your other sessions were signed out.");
    return null;
  }

  function closeSetup() {
    setMode("idle");
    setPasskeyLabel("");
    setTotp(null);
    setEmailSentTo(null);
    setFormError(null);
  }

  async function addTotp(code: string, label: string) {
    const r = await api.POST("/me/two-factor/totp", { body: { code, label: label.trim() || undefined } });
    if (!r.response.ok || !r.data) return (r.error as ApiError)?.message ?? "That code did not work.";
    setStatus(r.data.status);
    if (r.data.recoveryCodes) setCodes(r.data.recoveryCodes);
    closeSetup();
    flash.success("Authenticator app added. Your other sessions were signed out.");
    return null;
  }

  async function addEmail(code: string) {
    const r = await api.POST("/me/two-factor/email", { body: { code } });
    if (!r.response.ok || !r.data) return (r.error as ApiError)?.message ?? "That code did not work.";
    setStatus(r.data.status);
    closeSetup();
    flash.success("Email codes are on. Your other sessions were signed out.");
    return null;
  }

  async function remove(f: Factor) {
    setConfirmRemove(null);
    await guarded(`remove ${f.label}`, async () => {
      const r = await api.DELETE("/me/two-factor/factors/{factorId}", { params: { path: { factorId: f.id } } });
      if (r.response.ok && r.data) setStatus(r.data);
      return { response: r.response, error: r.error as ApiError };
    }, () => flash.success(`${f.label} removed. Your other sessions were signed out.`));
  }

  async function newCodes() {
    await guarded("make new recovery codes", async () => {
      const r = await api.POST("/me/two-factor/recovery-codes");
      if (r.response.ok && r.data) setCodes(r.data.codes);
      return { response: r.response, error: r.error as ApiError };
    }, () => load());
  }

  if (loadError) {
    return (
      <section className="mt-6 rounded-xl border border-tideline-line bg-tideline-paper p-5" aria-labelledby="two-factor-heading">
        <h2 id="two-factor-heading" className="text-sm font-semibold uppercase tracking-wide text-tideline-slate">Two-factor sign-in</h2>
        <p role="alert" className="mt-2 text-sm text-tideline-slate">
          We could not load your two-factor sign-in.{" "}
          <button type="button" className="underline" onClick={() => void load()}>Retry</button>
        </p>
      </section>
    );
  }

  const hasStrong = !!status?.factors.some((f) => f.kind !== "email");
  const hasEmail = !!status?.factors.some((f) => f.kind === "email");

  return (
    <section className="mt-6 rounded-xl border border-tideline-line bg-tideline-paper p-5" aria-labelledby="two-factor-heading">
      <h2 id="two-factor-heading" className="text-sm font-semibold uppercase tracking-wide text-tideline-slate">Two-factor sign-in</h2>
      <p className="mt-1 text-sm text-tideline-slate">
        After your password, PierKeeper asks for a second factor. A passkey or an authenticator app is the stronger choice.
        Email codes go to the same inbox that can reset your password. A passkey can also sign you in without a password.
      </p>
      {!status ? (
        <p className="mt-3 text-sm text-tideline-muted">Loading…</p>
      ) : (
        <>
          {status.factors.length === 0 ? (
            <p className="mt-3 text-sm text-tideline-slate">Two-factor sign-in is off.</p>
          ) : (
            <ul className="mt-3 divide-y divide-tideline-line rounded-lg border border-tideline-line" aria-label="Your second factors">
              {status.factors.map((f) => (
                <li key={f.id} className="flex flex-wrap items-center justify-between gap-2 p-3">
                  <div>
                    <p className="text-sm font-medium text-tideline-abyss">{f.label}</p>
                    <p className="text-xs text-tideline-muted">
                      {KIND_LABEL[f.kind]} · added {when(f.createdAt)}
                      {f.lastUsedAt ? ` · last used ${when(f.lastUsedAt)}` : ""}
                    </p>
                  </div>
                  {confirmRemove === f.id ? (
                    <div className="flex gap-2">
                      <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void remove(f)}>
                        Remove {f.label}
                      </Button>
                      <Button type="button" variant="secondary" size="sm" onClick={() => setConfirmRemove(null)}>
                        Keep
                      </Button>
                    </div>
                  ) : (
                    <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => setConfirmRemove(f.id)}>
                      Remove
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}

          {formError && (
            <p role="alert" className="mt-3 text-sm text-red-700">
              {formError}
            </p>
          )}

          {pending && (
            <RecentCheck
              status={status}
              what={pending.what}
              onPassed={async (s) => {
                setStatus(s);
                const p = pending;
                setPending(null);
                await p.run();
              }}
              onCancel={() => setPending(null)}
            />
          )}

          {!pending && mode === "passkey" && (
            <PasskeySetupForm label={passkeyLabel} onLabel={setPasskeyLabel} add={addPasskey} busy={busy} onCancel={closeSetup} />
          )}
          {!pending && mode === "totp" && totp && <TotpSetupForm setup={totp} add={addTotp} onCancel={closeSetup} />}
          {!pending && mode === "email" && (
            <EmailSetupForm sentTo={emailSentTo} add={addEmail} onResend={() => void startEmail()} onCancel={closeSetup} />
          )}

          {!pending && mode === "idle" && (
            <div className="mt-4 flex flex-wrap gap-3">
              {passkeysSupported() && (
                <Button type="button" disabled={busy} onClick={() => setMode("passkey")}>
                  Add a passkey
                </Button>
              )}
              <Button type="button" variant={passkeysSupported() ? "secondary" : undefined} disabled={busy} onClick={() => void startTotp()}>
                Add an authenticator app
              </Button>
              {!hasEmail && (
                <Button type="button" variant="secondary" disabled={busy} onClick={() => void startEmail()}>
                  Turn on email codes
                </Button>
              )}
            </div>
          )}

          {codes && <RecoveryCodes codes={codes} onDone={() => setCodes(null)} />}

          {hasStrong && !codes && (
            <div className="mt-4 flex flex-wrap items-center gap-3 text-sm text-tideline-slate">
              <span>
                Recovery codes left: <strong>{status.recoveryCodesLeft}</strong>
              </span>
              <Button type="button" variant="secondary" size="sm" disabled={busy || !!pending} onClick={() => void newCodes()}>
                Make new recovery codes
              </Button>
            </div>
          )}
        </>
      )}
    </section>
  );
}

function PasskeySetupForm({
  label,
  onLabel,
  add,
  busy,
  onCancel,
}: {
  label: string;
  onLabel: (v: string) => void;
  add: () => Promise<string | null>;
  busy: boolean;
  onCancel: () => void;
}) {
  const [error, setError] = useState<string | null>(null);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    const msg = await add();
    if (msg) setError(msg);
  }

  return (
    <form onSubmit={onSubmit} aria-label="Add a passkey" className="tideline-surface mt-4 space-y-3 rounded-lg border border-tideline-line p-4">
      <p className="text-sm text-tideline-slate">
        A passkey uses the face, the fingerprint or the PIN of this device, your phone, or a security key. It can sign you in
        without a password.
      </p>
      <TextField label="Name (optional)" value={label} onChange={(e) => onLabel(e.target.value)} placeholder="My laptop" maxLength={80} />
      {error && (
        <p role="alert" className="text-sm text-red-700">
          {error}
        </p>
      )}
      <div className="flex gap-3">
        <Button type="submit" disabled={busy}>
          {busy ? "Adding…" : "Create the passkey"}
        </Button>
        <Button type="button" variant="secondary" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

function TotpSetupForm({
  setup,
  add,
  onCancel,
}: {
  setup: TotpSetup;
  add: (code: string, label: string) => Promise<string | null>;
  onCancel: () => void;
}) {
  const [code, setCode] = useState("");
  const [label, setLabel] = useState("");
  const [error, setError] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(false);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    const msg = await add(code, label);
    setBusy(false);
    if (msg) setError(msg);
  }

  return (
    <form onSubmit={onSubmit} aria-label="Add an authenticator app" className="tideline-surface mt-4 space-y-3 rounded-lg border border-tideline-line p-4">
      <p className="text-sm text-tideline-slate">
        1. Scan this code with your authenticator app (for example Google Authenticator, Microsoft Authenticator or 1Password).
      </p>
      <img data-screenshot-hide src={setup.qrCode} alt="QR code for your authenticator app" width={180} height={180} className="rounded border border-tideline-line bg-white" />
      <p className="text-xs text-tideline-muted">
        Cannot scan? Enter this key: <code data-screenshot-hide className="break-all font-mono text-tideline-abyss">{setup.secret}</code>
      </p>
      <p className="text-sm text-tideline-slate">2. Enter the 6-digit code that the app shows.</p>
      <TextField label="Code" value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" inputMode="numeric" maxLength={32} error={error} required />
      <TextField label="Name (optional)" value={label} onChange={(e) => setLabel(e.target.value)} placeholder="My phone" maxLength={80} />
      <div className="flex gap-3">
        <Button type="submit" disabled={busy || code.trim() === ""}>
          {busy ? "Adding…" : "Add authenticator"}
        </Button>
        <Button type="button" variant="secondary" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

function EmailSetupForm({
  sentTo,
  add,
  onResend,
  onCancel,
}: {
  sentTo: string | null;
  add: (code: string) => Promise<string | null>;
  onResend: () => void;
  onCancel: () => void;
}) {
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(false);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    const msg = await add(code);
    setBusy(false);
    if (msg) setError(msg);
  }

  return (
    <form onSubmit={onSubmit} aria-label="Turn on email codes" className="tideline-surface mt-4 space-y-3 rounded-lg border border-tideline-line p-4">
      <p role="status" className="text-sm text-tideline-slate">
        We sent a 6-digit code to {sentTo ?? "your email address"}.
      </p>
      <TextField label="Code" value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" inputMode="numeric" maxLength={32} error={error} required />
      <div className="flex flex-wrap gap-3">
        <Button type="submit" disabled={busy || code.trim() === ""}>
          {busy ? "Checking…" : "Turn on email codes"}
        </Button>
        <Button type="button" variant="secondary" onClick={onResend}>
          Send a new code
        </Button>
        <Button type="button" variant="secondary" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const flash = useFlash();
  async function copy() {
    try {
      await navigator.clipboard.writeText(codes.join("\n"));
      flash.success("Recovery codes copied.");
    } catch {
      flash.error("Could not copy. Select the codes and copy them.");
    }
  }
  return (
    <div className="mt-4 rounded-lg border border-amber-300 bg-amber-50 p-4" role="region" aria-label="Your recovery codes">
      <p className="text-sm font-medium text-tideline-abyss">Save your recovery codes now. We show them only one time.</p>
      <p className="mt-1 text-sm text-tideline-slate">
        Each code signs you in one time if you lose your phone. Keep them in a password manager or print them.
      </p>
      <ul className="mt-3 grid grid-cols-2 gap-2 font-mono text-sm text-tideline-abyss">
        {codes.map((c) => (
          <li key={c} data-screenshot-hide>{c}</li>
        ))}
      </ul>
      <div className="mt-3 flex gap-3">
        <Button type="button" variant="secondary" size="sm" onClick={() => void copy()}>
          Copy codes
        </Button>
        <Button type="button" size="sm" onClick={onDone}>
          I saved my codes
        </Button>
      </div>
    </div>
  );
}
