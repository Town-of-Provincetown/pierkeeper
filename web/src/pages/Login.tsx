import { useEffect, useState, type FormEvent } from "react";
import { usePageTitle } from "../usePageTitle";
import { Link, useNavigate, useSearchParams } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import { AuthShell, AUTH_LINK_CLASS, AUTH_PRIMARY_BUTTON_CLASS, AUTH_SECONDARY_BUTTON_CLASS } from "../auth/ui";
import { TextField } from "../ui/TextField";
import { Button } from "../ui/Button";
import { useFlash } from "../flash/FlashProvider";
import type { components } from "@harbor/core";
import { api, resetCsrf } from "../auth/csrf";
import { TestLoginPicker } from "../auth/TestLoginPicker";
import { PreviewSignIn } from "../auth/PreviewSignIn";
import { goNext, safeNext } from "../auth/safeNext";
import { landingFor } from "../auth/landing";
import { tenantSlugFromPath } from "../tenant/base";
import { TwoFactorCodeForm, type TwoFactorMethod } from "../auth/TwoFactorCodeForm";
import { passkeysSupported } from "../auth/passkey";

export default function Login() {
  usePageTitle("Sign in");
  const { login, completeTwoFactor, completeTwoFactorPasskey, passkeySignIn, fetchMemberships } = useAuth();
  const flash = useFlash();
  const nav = useNavigate();
  const [params] = useSearchParams();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [testState, setTestState] = useState<components["schemas"]["TestLoginState"] | null>(null);
  const [credentials, setCredentials] = useState(false);
  const [testError, setTestError] = useState(false);
  // The methods of the second step, after a correct password (#632). null: no second step.
  const [twoFactor, setTwoFactor] = useState<TwoFactorMethod[] | null>(null);
  async function loadTestState() {
    setTestError(false);
    try {
      const { data, response } = await api.GET("/auth/test-login");
      if (!response.ok || !data) throw new Error("state unavailable");
      if (!data.unlocked) resetCsrf();
      setTestState(data);
    } catch {
      setTestError(true);
      setTestState({ enabled: false, unlocked: false });
    }
  }
  useEffect(() => { void loadTestState(); }, []);

  // Where to land after sign-in: the ?next= the guard set (e.g. from an email link), defaulting
  // to home. Only same-app relative paths are honored (no open redirect / protocol-relative).
  const next = safeNext(params.get("next"));
  const named = params.get("next") !== null;

  // After sign-in: a link that names a page (?next=) goes there. Without one, the person lands by
  // role (auth/landing.ts). This is the only place the role landing applies: "/" never redirects.
  // When the memberships cannot be read, the person goes to "/".
  async function afterSignIn() {
    if (named) {
      goNext(nav, next);
      return;
    }
    let to = "/";
    try {
      const ml = await fetchMemberships();
      if (ml) to = landingFor(ml);
    } catch {
      // The memberships are not available: "/" is a safe place.
    }
    goNext(nav, to);
  }

  // On a preview, an Admin or a Superuser goes on as after each sign-in. A Visitor or a Customer
  // cannot open a staff page, so a `next` in the console sends them to the front page of the town.
  async function afterPreviewChoice(choice: "visitor" | "customer" | "admin" | "superuser") {
    const town = tenantSlugFromPath(next);
    const staffPage = /^(\/[^/]+)?\/(console|admin)(\/|[?#]|$)/.test(next);
    if (choice === "visitor" || (choice === "customer" && staffPage)) goNext(nav, town ? `/${town}` : "/");
    else await afterSignIn();
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    const { ok, twoFactor: challenge } = await login(email, password);
    setBusy(false);
    if (ok) await afterSignIn();
    else if (challenge) {
      setPassword("");
      setTwoFactor(challenge.methods);
    } else flash.error("Invalid email or password.");
  }

  // A sign-in with only a passkey (#633). The passkey asks for the face, the fingerprint or the
  // device PIN, so it is two factors by itself.
  async function onPasskey() {
    setBusy(true);
    const r = await passkeySignIn();
    setBusy(false);
    if (r.ok) await afterSignIn();
    else flash.error(r.message ?? "The passkey did not sign you in.");
  }

  async function secondStepPasskey() {
    const r = await completeTwoFactorPasskey();
    if (r.ok) {
      await afterSignIn();
      return { ok: true };
    }
    if (r.status === 401) {
      setTwoFactor(null);
      flash.error("The sign-in step expired. Enter your password again.");
      return { ok: false, message: "The sign-in step expired." };
    }
    return { ok: false, message: r.message };
  }

  async function sendEmailCode() {
    const { data, error, response } = await api.POST("/auth/two-factor/email-code");
    if (response.status === 401) setTwoFactor(null);
    return { ok: response.ok, maskedEmail: data?.maskedEmail, message: error?.message };
  }

  async function submitSecondFactor(method: TwoFactorMethod, code: string) {
    const r = await completeTwoFactor(method, code);
    if (r.ok) {
      await afterSignIn();
      return { ok: true };
    }
    if (r.status === 401) {
      setTwoFactor(null);
      flash.error("The sign-in step expired. Enter your password again.");
      return { ok: false, message: "The sign-in step expired." };
    }
    return { ok: false, message: r.message };
  }

  if (twoFactor) {
    return (
      <AuthShell title="Two-step sign-in">
        <TwoFactorCodeForm
          methods={twoFactor}
          submit={submitSecondFactor}
          sendEmail={sendEmailCode}
          passkey={secondStepPasskey}
          submitLabel="Verify and sign in"
          onCancel={() => setTwoFactor(null)}
          cancelLabel="Start again"
        />
        <p className="mt-4 text-xs text-tideline-muted">
          Lost your second factor and your recovery codes? Email{" "}
          <a href="mailto:support@pierkeeper.com" className="font-medium text-tideline-slate underline hover:text-tideline-abyss">support@pierkeeper.com</a>.
        </p>
      </AuthShell>
    );
  }

  return (
    <AuthShell title="Sign in">
      {testError && <p role="alert" className="mb-4 text-sm text-tideline-abyss">
        Could not check test sign-in. <button type="button" onClick={() => void loadTestState()} className="font-medium text-tideline-magenta underline hover:text-tideline-magenta-hover">Retry</button>
      </p>}
      {testState === null ? <p role="status" className="text-sm text-tideline-slate">Loading sign-in options…</p> : testState.preview && !credentials ? <>
        <PreviewSignIn onDone={afterPreviewChoice} onBusyChange={setBusy} />
        <Button type="button" variant="secondary" className={`mt-4 w-full ${AUTH_SECONDARY_BUTTON_CLASS}`} disabled={busy} onClick={() => setCredentials(true)}>Use email and password</Button>
      </> : testState.enabled && !credentials ? <>
        <TestLoginPicker initiallyUnlocked={testState.unlocked} town={tenantSlugFromPath(next)} onSignedIn={() => void afterSignIn()} onBusyChange={setBusy} />
        <Button type="button" variant="secondary" className={`mt-4 w-full ${AUTH_SECONDARY_BUTTON_CLASS}`} disabled={busy} onClick={() => setCredentials(true)}>Use email and password</Button>
      </> : <>
      <form onSubmit={onSubmit}>
        <TextField label="Email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} required />
        <TextField label="Password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        <Button type="submit" className={`w-full ${AUTH_PRIMARY_BUTTON_CLASS}`} disabled={busy}>{busy ? "Signing in…" : "Sign in"}</Button>
      </form>
      {passkeysSupported() && <Button type="button" variant="secondary" className={`mt-4 w-full ${AUTH_SECONDARY_BUTTON_CLASS}`} disabled={busy} onClick={() => void onPasskey()}>Sign in with a passkey</Button>}
      {(testState.enabled || testState.preview) && <Button type="button" variant="secondary" className={`mt-4 w-full ${AUTH_SECONDARY_BUTTON_CLASS}`} disabled={busy} onClick={() => setCredentials(false)}>{testState.preview ? "Use preview sign-in" : "Use test sign-in"}</Button>}
      </>}
      <div className="mt-4 flex flex-wrap items-center justify-between gap-2 text-sm text-tideline-slate">
        <Link to={next !== "/" ? `/register?next=${encodeURIComponent(next)}` : "/register"} className={AUTH_LINK_CLASS}>Create account</Link>
        <Link to="/reset" className={AUTH_LINK_CLASS}>Forgot / set password</Link>
      </div>
      <p className="mt-3 text-center text-xs text-tideline-muted">
        Need help? <a href="mailto:support@pierkeeper.com" className="font-medium text-tideline-slate underline hover:text-tideline-abyss">support@pierkeeper.com</a>
      </p>
    </AuthShell>
  );
}
