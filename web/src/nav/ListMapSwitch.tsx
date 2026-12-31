import { DisplayModeSwitch } from "../ui/DisplayModeSwitch";
import { isDetailOnlyPosition, useOptionalConsole } from "./consoleState";

/**
 * The List and Map switch of a List Page. The chart under the Console is the map, so Map moves the
 * Console to Left side: the panel lists the records and the chart highlights them. List brings the
 * full list back in Half down. The page and the compact list show the same switch.
 */
export function ListMapSwitch() {
  const console = useOptionalConsole();
  if (!console?.enabled) return null;
  const mode = isDetailOnlyPosition(console.position) ? "map" : "list";
  return (
    <DisplayModeSwitch
      mode={mode}
      onChange={(next) => {
        if (next !== mode) console.requestPosition(next === "map" ? "left" : "half");
      }}
      options={[
        { value: "list", label: "List" },
        { value: "map", label: "Map" },
      ]}
    />
  );
}
