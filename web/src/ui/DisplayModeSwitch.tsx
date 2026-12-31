/** The switch between the ways to show one list, such as List and Map, or List and Kanban. */
export function DisplayModeSwitch<M extends string>({
  mode,
  onChange,
  options,
}: {
  mode: M;
  onChange: (mode: M) => void;
  options: readonly { value: M; label: string }[];
}) {
  return (
    <div
      role="group"
      aria-label="Display mode"
      className="inline-flex rounded-lg border border-tideline-line bg-tideline-paper p-0.5"
    >
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={mode === o.value}
          onClick={() => onChange(o.value)}
          className={`min-h-10 rounded-md px-3 py-1.5 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none ${
            mode === o.value ? "bg-tideline-abyss text-white" : "text-tideline-slate hover:text-tideline-abyss"
          }`}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}
