import { diagram, type SchemaBox } from "./diagram";

const { layout, lines, boxes } = diagram;

/** Splits the examples of a box into two lines at a comma, so that they fit the box. */
function exampleLines(examples: string): string[] {
  const parts = examples.split(", ");
  const rows = [""];
  for (const [i, part] of parts.entries()) {
    const text = i < parts.length - 1 ? `${part},` : part;
    const last = rows[rows.length - 1];
    if (last && `${last} ${text}`.length > 21) rows.push(text);
    else rows[rows.length - 1] = last ? `${last} ${text}` : text;
  }
  return rows;
}

/** The diagram of the Schema page. A selected box keeps its lines and its neighbors strong. */
export function SchemaDiagram({ selected, onSelect }: { selected?: string; onSelect: (id: string) => void }) {
  const near = new Set(
    lines.flatMap((line) => (line.from === selected || line.to === selected ? [line.from, line.to] : [])),
  );
  const strong = (box: SchemaBox) => !selected || box.id === selected || near.has(box.id);
  const ofSelected = (index: number) => lines[index].from === selected || lines[index].to === selected;

  return (
    <svg
      viewBox={`0 0 ${layout.width} ${layout.height}`}
      className="block h-auto w-full min-w-[1320px]"
      role="group"
      aria-label="Diagram of the parts of PierKeeper"
    >
      {layout.lines.map((line, index) =>
        line && (
          <path
            key={index}
            d={`M${line.points.map((point) => `${point.x} ${point.y}`).join("L")}`}
            fill="none"
            className={ofSelected(index) ? "stroke-tideline-abyss" : "stroke-tideline-muted"}
            strokeWidth={ofSelected(index) ? 2.5 : 1.25}
            opacity={!selected || ofSelected(index) ? 1 : 0.25}
          />
        ),
      )}
      {layout.lines.map((line, index) =>
        line && (
          <g key={index} opacity={!selected || ofSelected(index) ? 1 : 0.35} aria-hidden="true">
            <rect
              x={line.label.x - (line.label.text.length * 7.4 + 8) / 2}
              y={line.label.y - 10}
              width={line.label.text.length * 7.4 + 8}
              height={20}
              className="fill-tideline-paper"
            />
            <text x={line.label.x} y={line.label.y + 5} textAnchor="middle" fontSize={15} className="fill-tideline-slate">
              {line.label.text}
            </text>
          </g>
        ),
      )}
      {boxes.map((box) => {
        const at = layout.boxes[box.id];
        const isSelected = box.id === selected;
        return (
          <g
            key={box.id}
            role="button"
            tabIndex={0}
            aria-pressed={isSelected}
            aria-label={`${box.name}: ${box.examples}`}
            opacity={strong(box) ? 1 : 0.4}
            className="group cursor-pointer outline-none"
            onClick={() => onSelect(box.id)}
            onKeyDown={(event) => {
              if (event.key !== "Enter" && event.key !== " ") return;
              event.preventDefault();
              onSelect(box.id);
            }}
          >
            <rect
              x={at.x}
              y={at.y}
              width={at.width}
              height={at.height}
              rx={12}
              strokeWidth={isSelected ? 3 : 1.5}
              className={`${isSelected ? "fill-tideline-shoal stroke-tideline-abyss" : "fill-tideline-deep stroke-tideline-muted group-hover:fill-tideline-shoal"} group-focus-visible:stroke-tideline-magenta group-focus-visible:[stroke-width:4]`}
            />
            <text x={at.x + 14} y={at.y + 28} fontSize={18} fontWeight={600} className="fill-tideline-abyss">
              {box.name}
            </text>
            {exampleLines(box.examples).map((row, i) => (
              <text key={row} x={at.x + 14} y={at.y + 49 + i * 18} fontSize={14.5} className="fill-tideline-slate">
                {row}
              </text>
            ))}
          </g>
        );
      })}
    </svg>
  );
}
