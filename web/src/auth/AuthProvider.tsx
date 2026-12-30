import {
  createContext,
  useContext,
  useEffect,
  useState,
  useCallback,
  useRef,
  type ReactNode,
} from "react";
import type { PreviewRole } from "./PreviewSignIn";
import type { components } from "@harbor/core";
import type { StripeConnectInstance } from "@stripe/connect-js/pure";
import { api, apiFor, onTwoFactorRequired, onUnauthorized, resetCsrf, signalSessionEnd } from "./csrf";
import { needsTwoFactorStep } from "./twoFactorNeed";
import { secondStepWithPasskey, signInWithPasskey } from "./passkey";
import { useContextSlug } from "../tenant/context";
import { cachedViewer, clearCachedViewers, rememberViewer } from "../tenant/townCache";

export type Me = Omit<components["schemas"]["Me"], "features"> & {
  features?: components["schemas"]["MeFeatures"];
};

export type Membership = components["schemas"]["Membership"];

export type MembershipList = {
  identity: { displayName: string; email: string };
  municipalities: Membership[];
  isPlatformAdmin: boolean;
};

type AuthState = {
  me: Me | null;
  loading: boolean;
  refresh: () => Promise<void>;
  // login answers 202 with a challenge when the person must pass a second factor (#632).
  login: (
    email: string,
    password: string,
  ) => Promise<{ ok: boolean; status: number; twoFactor?: components["schemas"]["TwoFactorChallenge"] }>;
  // completeTwoFactor passes the second factor of a pending sign-in.
  completeTwoFactor: (
    method: components["schemas"]["TwoFactorMethod"],
    code: string,
  ) => Promise<{ ok: boolean; status: number; message?: string }>;
  // Passkeys (#633): a sign-in with only a passkey, and the passkey as the second step.
  passkeySignIn: () => Promise<{ ok: boolean; status: number; message?: string }>;
  completeTwoFactorPasskey: () => Promise<{ ok: boolean; status: number; message?: string }>;
  testLogin: (identityId: string, town?: string | null) => Promise<{ ok: boolean; status: number }>;
  previewSignIn: (role: PreviewRole) => Promise<{ ok: boolean }>;
  register: (
    email: string,
    password: string,
    displayName?: string,
  ) => Promise<{ ok: boolean; status: number }>;
  logout: () => Promise<void>;
  impersonate: (
    id: string,
    opts?: { deferViewer?: boolean },
  ) => Promise<{ ok: boolean; status: number; message?: string; apply?: () => void }>;
  stopImpersonation: () => Promise<{ ok: boolean; message?: string }>;
  retainConnectInstance: (instance: StripeConnectInstance) => void;
  requestReset: (email: string) => Promise<void>;
  setPassword: (token: string, password: string) => Promise<{ ok: boolean }>;
  verifyEmail: (token: string) => Promise<{ ok: boolean }>;
  // Unified-identity cross-municipality navigation (apex chooser):
  fetchMemberships: () => Promise<MembershipList | null>;
};

const Ctx = createContext<AuthState | null>(null);

export function useAuth() {
  const v = useContext(Ctx);
  if (!v) throw new Error("useAuth must be used within <AuthProvider>");
  return v;
}

/** The pauses before each new read of the viewer after a network failure. The last one repeats. */
const VIEWER_RETRY_DELAYS_MS = [1000, 2000, 5000, 15000];

function viewerRetryDelay(attempt: number): number {
  return VIEWER_RETRY_DELAYS_MS[Math.min(attempt, VIEWER_RETRY_DELAYS_MS.length - 1)];
}

export function AuthProvider({ children }: { children: ReactNode }) {
  // The viewer last read in this town (tenant/townCache.ts) draws the first frame after a change
  // of town; /auth/me is then read again.
  const slug = useContextSlug();
  const [me, setMe] = useState<Me | null>(() => cachedViewer(slug) ?? null);
  const [loading, setLoading] = useState(() => cachedViewer(slug) === undefined);
  useEffect(() => {
    if (!loading) rememberViewer(slug, me);
  }, [slug, me, loading]);
  // Closing onboarding must preserve Stripe authentication. Keep instances until
  // the app session in this town ends, so sign-out also clears components that already
  // unmounted.
  const connectInstances = useRef(new Set<StripeConnectInstance>());
  const identityId = useRef<string | null>(me?.id ?? null);
  const retainConnectInstance = useCallback((instance: StripeConnectInstance) => {
    connectInstances.current.add(instance);
  }, []);
  const clearConnectSessions = useCallback(() => {
    for (const instance of connectInstances.current) void instance.logout().catch(() => {});
    connectInstances.current.clear();
  }, []);

  // A change of town unmounts this provider (tenant/ContextShell.tsx). The embedded Stripe
  // sessions belong to the connected account of the old town, so end them.
  useEffect(() => () => clearConnectSessions(), [clearConnectSessions]);

  const applyViewer = useCallback(
    (next: Me | null) => {
      if (identityId.current !== next?.id) clearConnectSessions();
      // No viewer can also mean that the server had an error. refresh reports the end of a session.
      if (next && identityId.current !== null && identityId.current !== next.id) signalSessionEnd();
      identityId.current = next?.id ?? null;
      rememberViewer(slug, next);
      setMe(next);
      setLoading(false);
    },
    [clearConnectSessions, slug],
  );

  const refresh = useCallback(async () => {
    const { data, response } = await api.GET("/auth/me");
    // After a change of town, this provider does not know who was signed in before, so applyViewer
    // cannot see the end of that session. Another error does not prove that the session is gone.
    if (response.status === 401) signalSessionEnd();
    applyViewer(response.status === 200 && data ? (data as Me) : null);
  }, [applyViewer]);

  // The first read of the viewer. A network failure rejects the fetch with a TypeError ("Failed
  // to fetch"): the browser is offline, a tab wakes from sleep, or the server restarts in a
  // deploy. That is no defect of the page, so it does not go to Sentry. Read again after a
  // pause, and at once when the browser is online again. Until then the page shows the last
  // known viewer, or it waits.
  useEffect(() => {
    let live = true;
    let attempt = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const load = async () => {
      clearTimeout(timer);
      try {
        await refresh();
      } catch {
        if (live) timer = setTimeout(() => void load(), viewerRetryDelay(attempt++));
        return;
      }
      window.removeEventListener("online", onOnline);
    };
    const onOnline = () => {
      if (live) void load();
    };
    window.addEventListener("online", onOnline);
    void load();
    return () => {
      live = false;
      clearTimeout(timer);
      window.removeEventListener("online", onOnline);
    };
  }, [refresh]);

  // A 401 from a request can mean that the server session is gone. Then forget the signed-in
  // state, so every guard redirects to /login at once (see csrf.ts, onUnauthorized). But a 401 can
  // also come from a page of a town where the person is signed in and has no membership (one
  // session for every town). So ask /auth/me first, and forget the state only when it also
  // answers 401. One check runs at a time.
  const signedIn = useRef(false);
  signedIn.current = me !== null;
  const checking = useRef(false);
  useEffect(
    () =>
      onUnauthorized(() => {
        if (!signedIn.current || checking.current) return;
        checking.current = true;
        void (async () => {
          try {
            const { response } = await api.GET("/auth/me");
            if (response.status !== 401) return;
          } catch {
            return; // The network failed: that does not prove that the session is gone.
          } finally {
            checking.current = false;
          }
          clearConnectSessions();
          signalSessionEnd();
          identityId.current = null;
          resetCsrf();
          setMe(null);
        })();
      }),
    [clearConnectSessions],
  );

  // A 403 with field two_factor means that this place needs a stronger session (#634). Read
  // /auth/me again, so the layout shows the step in place. While the step shows, the requests of
  // the frame (counts in the bar) also answer 403: they do not read /auth/me again.
  const stepShown = useRef(false);
  stepShown.current = needsTwoFactorStep(me);
  useEffect(
    () =>
      onTwoFactorRequired(() => {
        if (!stepShown.current) void refresh();
      }),
    [refresh],
  );

  const login: AuthState["login"] = async (email, password) => {
    const { data, response } = await api.POST("/auth/login", { body: { email, password } });
    if (response.status === 200) await refresh();
    if (response.status === 202 && data && "twoFactorRequired" in data) {
      return { ok: false, status: 202, twoFactor: data };
    }
    return { ok: response.status === 200, status: response.status };
  };

  const completeTwoFactor: AuthState["completeTwoFactor"] = async (method, code) => {
    const { error, response } = await api.POST("/auth/two-factor/sign-in", { body: { method, code } });
    if (response.status === 200) await refresh();
    return { ok: response.status === 200, status: response.status, message: error?.message };
  };

  const passkeySignIn: AuthState["passkeySignIn"] = async () => {
    const r = await signInWithPasskey();
    if (r.ok) await refresh();
    return { ok: r.ok, status: r.status, message: r.message };
  };

  const completeTwoFactorPasskey: AuthState["completeTwoFactorPasskey"] = async () => {
    const r = await secondStepWithPasskey();
    if (r.ok) await refresh();
    return { ok: r.ok, status: r.status, message: r.message };
  };

  // testLogin selects a test account. On the root sign-in page `town` is the town named in
  // ?next=, so the server selects and audits the account against that town.
  const testLogin: AuthState["testLogin"] = async (identityId, town) => {
    const { response } = await apiFor(town ?? null).POST("/auth/test-login/select", { body: { identityId } });
    if (response.status === 200) await refresh();
    return { ok: response.status === 200, status: response.status };
  };

  // previewSignIn signs in as a demo person. Only a pull request preview serves it.
  const previewSignIn: AuthState["previewSignIn"] = async (role) => {
    const { response } = await api.POST("/auth/preview-sign-in", { body: { role } });
    if (response.status === 200) await refresh();
    return { ok: response.status === 200 };
  };

  // register creates an account. It posts to the root: an account belongs to no town, and the
  // server makes no town record.
  const register: AuthState["register"] = async (email, password, displayName) => {
    const { response } = await api.POST("/auth/register", {
      body: { email, password, displayName },
    });
    if (response.status === 200) await refresh();
    return { ok: response.status === 200, status: response.status };
  };

  const logout = async () => {
    // Before the request, because the answer can take a while. After it, for work that started
    // during the wait.
    signalSessionEnd();
    await api.POST("/auth/logout");
    signalSessionEnd();
    clearConnectSessions();
    clearCachedViewers();
    identityId.current = null;
    resetCsrf();
    setMe(null);
  };

  const impersonate: AuthState["impersonate"] = async (id, opts) => {
    const { data, error, response } = await api.POST("/admin/platform/people/{id}/impersonate", {
      params: { path: { id } },
    });
    if (response.status === 200) {
      signalSessionEnd();
      resetCsrf();
      clearCachedViewers();
      const apply = () => {
        if (data) applyViewer(data as Me);
        else void refresh();
      };
      if (!opts?.deferViewer) apply();
      return { ok: true, status: response.status, apply };
    }
    const message = (error as { message?: string } | undefined)?.message;
    return { ok: false, status: response.status, message };
  };

  const stopImpersonation: AuthState["stopImpersonation"] = async () => {
    const { data, error, response } = await api.POST("/auth/impersonation/stop");
    if (response.status === 200) {
      resetCsrf();
      clearCachedViewers();
      if (data) applyViewer(data as Me);
      else await refresh();
      return { ok: true };
    }
    if (response.status === 401 || response.status === 403) {
      clearConnectSessions();
      signalSessionEnd();
      clearCachedViewers();
      identityId.current = null;
      resetCsrf();
      setMe(null);
    }
    const message = (error as { message?: string } | undefined)?.message;
    return { ok: false, message };
  };

  const requestReset = async (email: string) => {
    await api.POST("/auth/request-password-reset", { body: { email } });
  };

  const setPassword: AuthState["setPassword"] = async (token, password) => {
    const { response } = await api.POST("/auth/set-password", { body: { token, password } });
    return { ok: response.status === 204 };
  };

  const verifyEmail: AuthState["verifyEmail"] = async (token) => {
    const { response } = await api.POST("/auth/verify-email", { body: { token } });
    return { ok: response.status === 204 };
  };

  const fetchMemberships: AuthState["fetchMemberships"] = useCallback(async () => {
    const { data, response } = await api.GET("/auth/memberships");
    return response.status === 200 && data ? (data as MembershipList) : null;
  }, []);

  return (
    <Ctx
      value={{
        me,
        loading,
        refresh,
        login,
        completeTwoFactor,
        passkeySignIn,
        completeTwoFactorPasskey,
        testLogin,
        previewSignIn,
        register,
        logout,
        impersonate,
        stopImpersonation,
        retainConnectInstance,
        requestReset,
        setPassword,
        verifyEmail,
        fetchMemberships,
      }}
    >
      {children}
    </Ctx>
  );
}
