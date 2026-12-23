// A WebGL canvas loses its picture after each frame, so a page screenshot shows an empty map.
// Each live map registers here. snapshotMaps draws each one again and copies the picture at
// once, before the browser clears it. This costs nothing until a person takes a screenshot
// (preserveDrawingBuffer would slow down every frame).

type SnapshotMap = { redraw: () => unknown; getCanvas: () => HTMLCanvasElement };

const maps = new Set<SnapshotMap>();

/** Add a live map. The returned function removes it. */
export function registerMapSnapshot(map: SnapshotMap): () => void {
  maps.add(map);
  return () => {
    maps.delete(map);
  };
}

/** The current picture of each live map, by its canvas. A map that cannot draw is left out. */
export function snapshotMaps(): Map<HTMLCanvasElement, HTMLCanvasElement> {
  const pictures = new Map<HTMLCanvasElement, HTMLCanvasElement>();
  for (const map of maps) {
    try {
      const source = map.getCanvas();
      if (source.width === 0 || source.height === 0) continue;
      const copy = document.createElement("canvas");
      copy.width = source.width;
      copy.height = source.height;
      const ctx = copy.getContext("2d");
      if (!ctx) continue;
      map.redraw();
      ctx.drawImage(source, 0, 0);
      pictures.set(source, copy);
    } catch (err) {
      // The rest of the page is still useful without this map.
      console.error("The map could not be copied for a screenshot:", err);
    }
  }
  return pictures;
}
