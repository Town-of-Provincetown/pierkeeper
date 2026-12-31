// clickTarget is the ONE click order on every harbor map. The first thing that wants the click
// takes it:
//   1. an inventory unit dot, then an inventory group marker (not while placing a mooring);
//   2. a place (`places`) whose area was clicked;
//   3. placing (`onPick`): a mooring is claimed, a mooring block shows its card, else the
//      point in the water is the new place;
//   4. the information pop-up: a mooring, else a 3D structure, else a mooring block (not on a
//      drawing page, where the clicks draw shapes), then a feature of a catalog layer that is on;
//   5. another linked town (the gentle click): a click anywhere inside its boundary, or on any
//      of its harbor layers, opens that town and does nothing else (whichTown; not while
//      placing, not on a drawing page);
//   6. a town that does not use PierKeeper shows its card (not while placing, not on a
//      drawing page);
//   7. the depth at that point (the touch way to read depth; there is no hover on a phone).
// A place's dot is a button of its own, so its clicks never reach the map. Pure, so tested.

export type ClickHits = {
  inventoryUnit: boolean; // a unit dot was hit AND the page handles unit clicks
  inventoryGroup: boolean; // a group marker was hit AND the page handles group clicks
  place: boolean; // a selectable place's area was hit AND the page handles onSelect
  mooring: boolean;
  paton?: boolean;
  structure?: boolean;
  block: boolean;
  permitArea?: boolean;
  catalog?: boolean; // a feature of a data catalog layer (catalogLayers.ts)
  picking: boolean; // the page set onPick
  drawing?: boolean; // a drawing page (useMapEditor) owns the clicks: no pop-ups
  town?: boolean; // a town without PierKeeper was hit AND the map draws the towns
  otherTown?: boolean; // another linked town was hit (whichTown) AND the page handles onTownClick
};

export type ClickTarget =
  | "inventory-unit"
  | "inventory-group"
  | "place"
  | "pick-mooring"
  | "pick-point"
  | "popup-mooring"
  | "popup-paton"
  | "popup-structure"
  | "popup-block"
  | "popup-permit-area"
  | "popup-catalog"
  | "other-town"
  | "town"
  | "depth";

export function clickTarget(h: ClickHits): ClickTarget {
  if (!h.picking && h.inventoryUnit) return "inventory-unit";
  if (!h.picking && h.inventoryGroup) return "inventory-group";
  if (h.place) return "place";
  if (h.picking) {
    if (h.mooring) return "pick-mooring";
    if (h.block) return "popup-block"; // a survey block is never a place to put a mooring
    return "pick-point";
  }
  if (!h.drawing && h.mooring) return "popup-mooring";
  if (!h.drawing && h.paton) return "popup-paton";
  if (!h.drawing && h.structure) return "popup-structure";
  if (!h.drawing && h.block) return "popup-block";
  if (!h.drawing && h.permitArea) return "popup-permit-area";
  if (!h.drawing && h.catalog) return "popup-catalog";
  if (!h.drawing && h.otherTown) return "other-town";
  if (!h.drawing && h.town) return "town";
  return "depth";
}
