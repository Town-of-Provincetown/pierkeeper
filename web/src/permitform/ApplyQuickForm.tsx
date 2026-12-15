import { useEffect, useState, type FormEvent } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { clearPurchaseToken, setPurchaseToken } from "../auth/purchaseToken";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { money } from "../lib/format";
import { useFormErrors, fieldBorder, FieldError } from "../lib/formErrors";
import { Button } from "../ui/Button";
import { FormStep } from "../ui/FormStep";
import { InvoicePayPanel } from "../invoice/InvoicePayPanel";
import { accountLine } from "../sales/accountText";
import { useProfileCapture, ProfileCapture } from "../pages/ProfileCapture";
import { placementReasons } from "./placement";
import { PermitChoice } from "./PermitChoice";
import type { PermitChoiceState } from "./usePermitChoice";
import { Basket, ProductsRow, PurchaseDone } from "./ShopSection";
import { purchaseBody, shopGap, useShop, type PurchaseSettlement } from "./useShop";

type MyAccount = components["schemas"]["MyAccount"];

function applyErrorMessage(error: unknown): string {
  const direct = serverMessage(error);
  if (direct) return direct;
  if (error && typeof error === "object" && "reasons" in error) {
    const reasons = (error as { reasons?: unknown }).reasons;
    if (Array.isArray(reasons)) {
      return `That location is not allowed: ${placementReasons(reasons.map(String))}.`;
    }
  }
  return "Couldn't send the application. Please try again.";
}

function applyErrorField(error: unknown): string | null {
  const f = serverField(error);
  if (f) return f;
  if (error && typeof error === "object" && "reasons" in error) {
    return "point";
  }
  return null;
}

// A purchase in progress: pay now opens the invoice pay panel; on account is done at once.
type Purchase = { kind: "pay"; invoiceId: string; reference: string } | { kind: "account"; totalCents: number };

// ApplyQuickForm is the person's own apply form: the same quick form the harbormaster uses to
// issue a permit in the office (PermitChoice), then who you are, the estimated fee, and Submit.
// The /apply page shows it in full; the harbor map shows it `compact` in its side box, where the
// map itself places the mooring (`hostMap`). The caller owns the choice state (usePermitChoice),
// so the harbor map can drive it.
// The products sold online sit beside the permits in "What and where" (useShop): picking one
// opens the basket in place of the permit's fields; a member pays now or puts it on account, a
// guest pays now with only an email, through a purchase token. The invoice is paid in place with
// the ONE pay panel (InvoicePayPanel).
export function ApplyQuickForm({
  c,
  brand,
  loggedIn,
  authReady,
  compact = false,
  hostMap = false,
}: {
  c: PermitChoiceState;
  brand: string;
  loggedIn: boolean;
  authReady: boolean;
  compact?: boolean;
  hostMap?: boolean;
}) {
  const navigate = useNavigate();
  const location = useLocation();
  const flash = useFlash();
  const fe = useFormErrors();
  const cap = useProfileCapture(loggedIn, authReady);
  const [email, setEmail] = useState("");
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState<null | { waitlist: boolean }>(null);
  const [errorField, setErrorField] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [fee, setFee] = useState<number | null>(null);

  // The shop: the basket, the member's account (may they buy on account), the settlement, and
  // the purchase in progress.
  const shop = useShop();
  const [account, setAccount] = useState<MyAccount | null>(null);
  const [settlement, setSettlement] = useState<PurchaseSettlement>("pay_now");
  const [purchase, setPurchase] = useState<Purchase | null>(null);

  const t = c.type;
  const waitlist = t?.state === "waitlist" || (t?.spatialMode === "mooring" && c.mooringMode === "field_waitlist");
  const loaFt = c.loaFt;
  const shopping = shop.active && !t;

  // A permit and a basket are never both open: choosing a permit clears the basket.
  useEffect(() => {
    if (c.typeId) {
      shop.clear();
      setPurchase(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.typeId]);

  // A member's account, read once the basket opens: may they put it on account, and the limit.
  useEffect(() => {
    if (!loggedIn || !shopping || account) return;
    void api.GET("/me/account").then(({ data }) => {
      if (data) setAccount(data);
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loggedIn, shopping]);

  function pickProduct(id: string) {
    c.chooseType("");
    setPurchase(null);
    setErrorField(null);
    setErrorMessage(null);
    shop.pick(id);
  }

  function shopAgain() {
    clearPurchaseToken();
    setPurchase(null);
    shop.clear();
  }

  async function buy() {
    if (busy) return;
    fe.clearAll();
    setErrorField(null);
    setErrorMessage(null);
    const gap = shopGap(shop.lines, loggedIn, email);
    if (gap) {
      flash.error(gap);
      return;
    }
    const chosen: PurchaseSettlement = loggedIn && account?.accountAllowed ? settlement : "pay_now";
    setBusy(true);
    const { data, error, response } = await api.POST("/shop/purchases", { body: purchaseBody(shop.products ?? [], shop.qty, chosen, loggedIn ? undefined : email) });
    setBusy(false);
    if (!response.ok || !data) {
      const msg = serverMessage(error) ?? "Couldn't record the purchase. Please try again.";
      const field = serverField(error) ?? null;
      if (field === "email") {
        fe.setFieldError("email", msg);
      } else {
        setErrorField(field);
        setErrorMessage(msg);
      }
      if (!field?.startsWith("lines")) flash.error(msg);
      // A product that went off sale: read the list again so it leaves the basket.
      if (field?.startsWith("lines")) void shop.reload();
      return;
    }
    if (data.settlement === "account") {
      setPurchase({ kind: "account", totalCents: data.totalCents });
      return;
    }
    if (!data.invoiceId) {
      flash.error("The purchase was recorded, but its invoice is missing. Contact the harbormaster.");
      return;
    }
    // A guest's token opens this one invoice on the payment routes; it is set BEFORE the pay
    // panel reads the invoice.
    if (data.purchaseToken) setPurchaseToken({ token: data.purchaseToken, invoiceId: data.invoiceId });
    setPurchase({ kind: "pay", invoiceId: data.invoiceId, reference: data.reference ?? "" });
  }

  // A refused spot, mooring, or map pin stays marked until the person changes it.
  useEffect(() => {
    if (errorField === "inventoryUnitId") {
      setErrorField(null);
      setErrorMessage(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.unitId]);

  useEffect(() => {
    if (errorField === "mooringId") {
      setErrorField(null);
      setErrorMessage(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.mooringId]);

  useEffect(() => {
    if (errorField === "mooringFieldId") {
      setErrorField(null);
      setErrorMessage(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.mooringFieldId]);

  useEffect(() => {
    if (errorField === "point") {
      setErrorField(null);
      setErrorMessage(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.newPoint?.lng, c.newPoint?.lat]);

  // The estimated fee, priced by the server exactly as the grant bills it (a per-foot permit
  // needs the boat's length first).
  useEffect(() => {
    setFee(null);
    if (!t) return;
    const query: { loaFt?: number } = {};
    if (loaFt && loaFt > 0) query.loaFt = loaFt;
    void api.GET("/apply/permit-types/{id}/quote", { params: { path: { id: t.id }, query } }).then(({ data }) => {
      if (data) setFee(data.feeCents);
    });
  }, [t, loaFt]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (busy || !t) return;
    fe.clearAll();
    setErrorField(null);
    setErrorMessage(null);
    const gap = c.missingDetail();
    if (gap) {
      if (gap.field) {
        setErrorField(gap.field);
        setErrorMessage(gap.message);
      }
      flash.error(gap.message);
      return;
    }
    let bad = false;
    if (!loggedIn && !email.trim()) {
      fe.setFieldError("email", "Email is required.");
      bad = true;
    }
    if (cap.validate(fe)) bad = true;
    if (bad) {
      flash.error("Please fix the highlighted fields.");
      return;
    }

    const sel = c.selection();
    const body: components["schemas"]["ApplyRequest"] = { permitTypeId: sel.permitTypeId, fieldValues: sel.fieldValues };
    if (sel.inventoryUnitId) body.inventoryUnitId = sel.inventoryUnitId;
    if (t.spatialMode === "mooring") {
      if (sel.mooringFieldId) {
        body.kind = "field_waitlist";
        body.mooringFieldId = sel.mooringFieldId;
      } else if (sel.mooringId) {
        body.kind = "claim_existing";
        body.mooringId = sel.mooringId;
      } else if (sel.point) {
        body.kind = "point";
        body.point = sel.point;
      }
    }
    // A saved boat goes by id: the server reads its length, so a person never sets their own price.
    if (sel.vesselId) body.vesselId = sel.vesselId;
    else if (sel.vessel) body.vessel = { name: sel.vessel.name, type: sel.vessel.type, loaFt: sel.vessel.loaFt ?? 0 };
    if (!loggedIn) body.applicant = { email: email.trim() };
    const profile = cap.payload();
    if (Object.keys(profile).length > 0) body.profile = profile;

    setBusy(true);
    const { data, error } = await api.POST("/applications", { body });
    setBusy(false);
    if (error || !data) {
      const msg = applyErrorMessage(error);
      const field = applyErrorField(error);
      if (field === "email") {
        fe.setFieldError("email", msg);
      } else if (field?.startsWith("profile.")) {
        fe.setFieldError(`field.${field.slice("profile.".length)}`, msg);
      } else {
        setErrorField(field);
        setErrorMessage(msg);
      }
      flash.error(msg);
      // A spot taken a moment ago: read the types again so it shows as taken.
      if (field === "inventoryUnitId") void c.reloadTypes();
      return;
    }
    // A signed-in person lands on the record, to see the cost and finish anything outstanding.
    if (loggedIn) {
      navigate(`/permits/${data.id}`);
      return;
    }
    setDone({ waitlist: data.status === "waitlisted" });
  }

  if (done) {
    return (
      <div role="status" aria-label="Application sent" className="rounded-lg border border-green-200 bg-green-50 p-4 text-sm text-green-800">
        <p className="font-medium">{done.waitlist ? "You're on the waitlist." : "Application sent."}</p>
        <p className="mt-1">
          {done.waitlist ? "We'll email you when a spot opens." : "The harbormaster reviews it and emails you as it moves along."} Check your inbox for a link to
          set your password and follow it.
        </p>
      </div>
    );
  }

  const gap = c.loaded ? c.missing() : null;
  const hasShop = (shop.products?.length ?? 0) > 0;
  const shopGapNow = shopping ? shopGap(shop.lines, loggedIn, email) : null;

  return (
    <form onSubmit={submit} className={compact ? "space-y-4" : "space-y-4"} noValidate>
      <FormStep n={1} title="What and where" compact={compact}>
        <PermitChoice
          c={c}
          brand={brand}
          errorField={errorField}
          errorMessage={errorMessage}
          onClearError={(f) => {
            if (errorField === f) {
              setErrorField(null);
              setErrorMessage(null);
            }
          }}
          compact={compact}
          hostMap={hostMap}
          heading={hasShop ? "Permits" : undefined}
          afterTypes={hasShop ? <ProductsRow shop={shop} loggedIn={loggedIn} brand={brand} onPick={pickProduct} /> : null}
        />
        {shopping && !purchase && <Basket shop={shop} loggedIn={loggedIn} errorField={errorField} errorMessage={errorMessage} />}
      </FormStep>

      {(t || shopping) && !purchase && (
        <FormStep n={2} title="You" compact={compact}>
          <div className="space-y-3 text-sm">
            {!loggedIn && (
              <>
                <label className="block">
                  <span className="mb-1 block text-slate-600">
                    Email<span className="text-red-500"> *</span>
                  </span>
                  <input
                    id="apply-email"
                    type="email"
                    autoComplete="email"
                    className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(fe.errors.email)}`}
                    placeholder="you@example.com"
                    value={email}
                    onChange={(e) => {
                      fe.clearField("email");
                      setEmail(e.target.value);
                    }}
                  />
                  <FieldError msg={fe.errors.email} />
                </label>
                <p className="text-xs text-slate-500">
                  Have an account?{" "}
                  <Link to={`/login?next=${encodeURIComponent(window.location.pathname)}`} className="underline" style={{ color: brand }}>
                    Sign in
                  </Link>{" "}
                  to use your saved boats and details.
                </p>
              </>
            )}
            {t && <ProfileCapture cap={cap} fe={fe} />}
            {shopping && loggedIn && <p className="text-slate-500">The receipt goes to your email.</p>}
          </div>
        </FormStep>
      )}

      {shopping && purchase?.kind === "account" && <PurchaseDone totalCents={purchase.totalCents} onAgain={shopAgain} />}

      {shopping && purchase?.kind === "pay" && (
        <div className="space-y-2">
          <InvoicePayPanel invoiceId={purchase.invoiceId} returnTo={location.pathname} purchase={{ reference: purchase.reference }} />
          <button type="button" className="text-sm underline text-slate-500" onClick={shopAgain}>
            Buy something else
          </button>
        </div>
      )}

      {shopping && !purchase && (
        <div className={compact ? "space-y-2" : "space-y-3 rounded-xl border bg-white p-5 shadow-xs"}>
          {loggedIn && account?.accountAllowed && (
            <div className="space-y-1 text-sm" role="radiogroup" aria-label="How to pay">
              <label className="flex items-center gap-2">
                <input type="radio" name="shop-settlement" checked={settlement === "pay_now"} onChange={() => setSettlement("pay_now")} />
                Pay now
              </label>
              <label className="flex items-center gap-2">
                <input type="radio" name="shop-settlement" checked={settlement === "account"} onChange={() => setSettlement("account")} />
                Put it on my account
              </label>
              <p className="text-xs text-slate-500">{accountLine({ allowed: true, limitCents: account.limitCents, unpaidCents: account.unbilledCents })}</p>
              {errorField === "settlement" && errorMessage && (
                <p role="alert" className="text-xs text-red-600">
                  {errorMessage}
                </p>
              )}
            </div>
          )}
          <Button type="button" onClick={() => void buy()} disabled={busy || !!shopGapNow} style={{ background: brand }} className={compact ? "w-full" : ""}>
            {busy
              ? "Sending…"
              : loggedIn && account?.accountAllowed && settlement === "account"
                ? `Put ${money(shop.totalCents)} on my account`
                : `Pay ${money(shop.totalCents)}`}
          </Button>
          {shopGapNow && <p className="w-full text-xs text-slate-500">{shopGapNow}</p>}
        </div>
      )}

      {t && (
        <div className={compact ? "space-y-2" : "flex flex-wrap items-center justify-between gap-3 rounded-xl border bg-white p-5 shadow-xs"}>
          <div className="text-sm" aria-label="Estimated fee">
            <span className="text-slate-500">Estimated fee </span>
            <span className="font-semibold text-slate-800">
              {fee == null ? "…" : money(fee)}
            </span>
            <span className="block text-xs text-slate-400">
              {t.pricingMode === "per_foot" && !(loaFt && loaFt > 0)
                ? `${money(t.priceCents)} per foot. Add your boat to see the fee.`
                : "Billed when the harbormaster approves it."}
            </span>
          </div>
          <Button type="submit" disabled={busy || !!gap} style={{ background: brand }} className={compact ? "w-full" : ""}>
            {busy ? "Sending…" : waitlist ? "Join the waitlist" : "Submit application"}
          </Button>
          {gap && <p className="w-full text-xs text-slate-500">{gap}</p>}
        </div>
      )}
    </form>
  );
}
