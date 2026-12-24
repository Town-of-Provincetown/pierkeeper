/** One drop-down filter for the Filter Bar of a List Page. An empty value means no filter. */
export function FilterSelect({
  label,
  allLabel,
  value,
  onChange,
  options,
}: {
  label: string;
  /** The text of the first choice, such as "All types". */
  allLabel: string;
  value: string;
  onChange: (value: string | null) => void;
  options: readonly { value: string; label: string }[];
}) {
  return (
    <select
      aria-label={label}
      value={value}
      onChange={(e) => onChange(e.target.value || null)}
      className="min-h-11 max-w-full rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss sm:min-h-10"
    >
      <option value="">{allLabel}</option>
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  );
}
