import { fieldBorder, FieldError } from "../lib/formErrors";
import { DocumentField, type DocumentConfig } from "./DocumentField";
import { StaffTextarea } from "./StaffTextarea";

export type FieldKind =
  | "text"
  | "textarea"
  | "number"
  | "date"
  | "select"
  | "boolean"
  | "address"
  | "document";

/** The value shape for an `address` field — a nested object. */
export type AddressValue = {
  street?: string;
  street2?: string;
  city?: string;
  state?: string;
  zip?: string;
};

export type DynField = {
  key: string;
  label: string;
  type: FieldKind;
  required?: boolean;
  options?: string[];
  config?: DocumentConfig; // for type=document
  staffText?: boolean; // for type=textarea: only staff read it, so "@" links a record
};

/**
 * Shared per-field render switch (text/number/date/select/boolean), extracted from
 * Apply.tsx so the same renderer drives both the apply form and the vessel form.
 * Parameterized on `idPrefix` (the value-map key convention): the element id is
 * `${idPrefix}-${field.key}` (Apply passes `apply-field` + the field UUID; vessels pass
 * `vessel-field` + the field_key). `onChange` receives the raw new value — a string for
 * text/number/date/select, a boolean for the checkbox.
 */
export function DynamicField({
  field,
  value,
  onChange,
  onBlur,
  error,
  idPrefix,
  documentCustomerUserId,
  onDocumentBusyChange,
}: {
  field: DynField;
  value: unknown;
  onChange: (v: unknown) => void;
  onBlur?: () => void;
  error?: string;
  idPrefix: string;
  documentCustomerUserId?: string;
  onDocumentBusyChange?: (busy: boolean) => void;
}) {
  const id = `${idPrefix}-${field.key}`;
  if (field.type === "document") {
    return (
      <div className="block">
        <label htmlFor={id} className="block text-slate-600 mb-1">
          {field.label}
          {field.required && <span className="text-red-500"> *</span>}
        </label>
        {field.config?.instructions && (
          <span className="mb-1 block text-xs text-slate-400">{field.config.instructions}</span>
        )}
        <DocumentField
          onBusyChange={onDocumentBusyChange}
          customerUserId={documentCustomerUserId}
          idPrefix={id}
          value={value}
          onChange={onChange}
          config={field.config}
          fieldLabel={field.label}
          instructions={field.config?.instructions}
          error={error}
        />
      </div>
    );
  }
  if (field.type === "textarea" && field.staffText) {
    return (
      <div className="block">
        <label htmlFor={id} className="block text-slate-600 mb-1">
          {field.label}
          {field.required && <span className="text-red-500"> *</span>}
        </label>
        <StaffTextarea
          id={id}
          rows={3}
          aria-invalid={error ? true : undefined}
          className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(error)}`}
          value={(value as string) ?? ""}
          onValue={onChange}
          onBlur={onBlur}
        />
        <FieldError msg={error} />
      </div>
    );
  }
  return (
    <label className="block">
      <span className="block text-slate-600 mb-1">
        {field.label}
        {field.required && field.type !== "boolean" && <span className="text-red-500"> *</span>}
      </span>
      {field.type === "address" ? (
        <AddressInput
          idPrefix={id}
          value={(value as AddressValue | undefined) ?? {}}
          onChange={onChange}
          onBlur={onBlur}
          error={error}
        />
      ) : field.type === "select" ? (
        <select
          id={id}
          aria-invalid={error ? true : undefined}
          className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(error)}`}
          value={(value as string) ?? ""}
          onChange={(e) => onChange(e.target.value)}
        >
          <option value="">Select…</option>
          {(field.options ?? []).map((o) => (
            <option key={o} value={o}>{o}</option>
          ))}
        </select>
      ) : field.type === "textarea" ? (
        <textarea
          id={id}
          rows={3}
          aria-invalid={error ? true : undefined}
          className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(error)}`}
          value={(value as string) ?? ""}
          onChange={(e) => onChange(e.target.value)}
          onBlur={onBlur}
        />
      ) : field.type === "boolean" ? (
        <span className={`inline-flex items-center gap-2 ${error ? "rounded px-1.5 py-0.5 ring-1 ring-red-400" : ""}`}>
          <input
            id={id}
            type="checkbox"
            aria-invalid={error ? true : undefined}
            checked={!!value}
            onChange={(e) => onChange(e.target.checked)}
          />
          <span className="text-slate-500">Yes</span>
        </span>
      ) : (
        <input
          id={id}
          aria-invalid={error ? true : undefined}
          className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(error)}`}
          type={field.type === "number" ? "number" : field.type === "date" ? "date" : "text"}
          value={(value as string) ?? ""}
          onChange={(e) => onChange(e.target.value)}
          onBlur={onBlur}
        />
      )}
      <FieldError msg={error} />
    </label>
  );
}

/**
 * The nested address sub-form (Street / Street 2 / City / State / ZIP). The whole
 * value is one object; each input merges its part back via onChange. Rendered inside a
 * DynamicField label, so the field's own label + required marker + error live in the
 * parent; these sub-inputs carry their own accessible labels.
 */
function AddressInput({
  idPrefix,
  documentCustomerUserId,
  onDocumentBusyChange,
  value,
  onChange,
  onBlur,
  error,
}: {
  idPrefix: string;
  documentCustomerUserId?: string;
  onDocumentBusyChange?: (busy: boolean) => void;
  value: AddressValue;
  onChange: (v: AddressValue) => void;
  onBlur?: () => void;
  error?: string;
}) {
  const set = (patch: Partial<AddressValue>) => onChange({ ...value, ...patch });
  const cls = `w-full rounded-lg border px-3 py-2 ${fieldBorder(error)}`;
  // A per-field autocomplete "section" token so the browser fills each address as one unit
  // and never cross-fills two addresses (e.g. mailing vs seasonal) on the same form.
  const sec = `section-${idPrefix.replace(/[^a-zA-Z0-9]+/g, "-")}`;
  return (
    <div
      className="space-y-2"
      onBlur={(e) => {
        if (onBlur && !e.currentTarget.contains(e.relatedTarget as Node | null)) {
          onBlur();
        }
      }}
    >
      <label className="block">
        <span className="sr-only">Street</span>
        <input
          id={`${idPrefix}-street`}
          name={`${idPrefix}-street`}
          autoComplete={`${sec} address-line1`}
          className={cls}
          placeholder="Street"
          aria-label="Street"
          value={value.street ?? ""}
          onChange={(e) => set({ street: e.target.value })}
        />
      </label>
      <label className="block">
        <span className="sr-only">Street line 2</span>
        <input
          id={`${idPrefix}-street2`}
          name={`${idPrefix}-street2`}
          autoComplete={`${sec} address-line2`}
          className={cls}
          placeholder="Apt, suite, etc. (optional)"
          aria-label="Street line 2"
          value={value.street2 ?? ""}
          onChange={(e) => set({ street2: e.target.value })}
        />
      </label>
      <div className="grid grid-cols-6 gap-2">
        <label className="col-span-3 block">
          <span className="sr-only">City</span>
          <input
            id={`${idPrefix}-city`}
            name={`${idPrefix}-city`}
            autoComplete={`${sec} address-level2`}
            className={cls}
            placeholder="City"
            aria-label="City"
            value={value.city ?? ""}
            onChange={(e) => set({ city: e.target.value })}
          />
        </label>
        <label className="col-span-1 block">
          <span className="sr-only">State</span>
          <input
            id={`${idPrefix}-state`}
            name={`${idPrefix}-state`}
            autoComplete={`${sec} address-level1`}
            className={cls}
            placeholder="State"
            aria-label="State"
            value={value.state ?? ""}
            onChange={(e) => set({ state: e.target.value })}
          />
        </label>
        <label className="col-span-2 block">
          <span className="sr-only">ZIP</span>
          <input
            id={`${idPrefix}-zip`}
            name={`${idPrefix}-zip`}
            autoComplete={`${sec} postal-code`}
            className={cls}
            placeholder="ZIP"
            aria-label="ZIP"
            value={value.zip ?? ""}
            onChange={(e) => set({ zip: e.target.value })}
          />
        </label>
      </div>
    </div>
  );
}
