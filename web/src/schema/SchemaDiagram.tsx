import { boxRows, type Diagram, type SchemaBox, type Scope } from "./diagram";

/** The diagram of the Schema page. A selected box keeps its lines and its neighbors strong. */
export function SchemaDiagram({ diagram, selected, onSelect, scope }: {
  diagram: Diagram;
  selected?: string;
  onSelect: (id: string) => void;
  scope: Scope;
}) {
  const { layout, lines, boxes } = diagram;
  const near = new Set(
    lines.flatMap((line) => (line.from === selected || line.to === selected ? [line.from, line.to] : [])),
  );
  const strong = (box: SchemaBox) => !selected || box.id === selected || near.has(box.id);
  const ofSelected = (index: number) => lines[index].from === selected || lines[index].to === selected;

  return (
    <svg
      viewBox={`0 0 ${layout.width} ${layout.height}`}
      className="block h-auto w-full min-w-[1080px]"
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
              x={line.label.x - (line.label.text.length * 8.3 + 8) / 2}
              y={line.label.y - 10}
              width={line.label.text.length * 8.3 + 8}
              height={20}
              className="fill-tideline-paper"
            />
            <text x={line.label.x} y={line.label.y + 5} textAnchor="middle" fontSize={17} className="fill-tideline-slate">
              {line.label.text}
            </text>
          </g>
        ),
      )}
      {boxes.map((box) => {
        const at = layout.boxes[box.id];
        const isSelected = box.id === selected;
        const rows = boxRows(box, scope);
        return (
          <g
            key={box.id}
            role="button"
            tabIndex={0}
            aria-pressed={isSelected}
            aria-label={`${box.name}: ${rows.join(box.counts && scope.counts ? ", " : " ")}`}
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
            <text x={at.x + 14} y={at.y + 28} fontSize={20} fontWeight={600} className="fill-tideline-abyss">
              {box.name}
            </text>
            {rows.map((row, i) => (
              <text key={row} x={at.x + 13} y={at.y + 51 + i * 19} fontSize={16} className="fill-tideline-slate">
                {row}
              </text>
            ))}
          </g>
        );
      })}
    </svg>
  );
}
