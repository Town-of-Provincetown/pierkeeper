// The ONE fake of maplibre-gl for tests. jsdom cannot run MapLibre (convention #17), so a test
// that mounts a map replaces the module with this fake:
//
//   vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);
//
// The fake map fires "load" and "style.load" as soon as a handler is added, and records what the code drew:
// `mapMock.maps` (each map's options, controls, sources, layers, handlers), `mapMock.markers`
// and `mapMock.popups`. A test asserts on them, or clicks a recorded handler. Call
// `mapMock.reset()` in beforeEach.

import { vi } from "vitest";

type Handler = (...args: unknown[]) => void;

// A fake of one MapLibre input handler (dragPan, scrollZoom, ...).
export class FakeHandler {
  enabled = true;
  enable() {
    this.enabled = true;
  }
  disable() {
    this.enabled = false;
  }
  isEnabled() {
    return this.enabled;
  }
}

export class FakeTouchZoomRotateHandler extends FakeHandler {
  rotationEnabled = true;
  enableRotation = vi.fn(() => {
    this.rotationEnabled = true;
  });
  disableRotation = vi.fn(() => {
    this.rotationEnabled = false;
  });
}

export class FakeMap {
  options: Record<string, unknown>;
  controls: { control: unknown; position?: string; element: HTMLElement | null }[] = [];
  sources = new Map<string, { spec: unknown; data?: unknown }>();
  layers = new Map<string, Record<string, unknown>>();
  layout = new Map<string, Record<string, unknown>>();
  filters = new Map<string, unknown>();
  images = new Map<string, unknown>();
  handlers: { event: string; layer?: string; fn: Handler }[] = [];
  removed = false;
  // The input handlers of the map. `interactive` is true when all 6 core 2D handlers are on.
  // `canTilt3D` is true when both dragRotate and touchPitch are enabled.
  dragPan = new FakeHandler();
  scrollZoom = new FakeHandler();
  boxZoom = new FakeHandler();
  dragRotate = new FakeHandler();
  keyboard = new FakeHandler();
  doubleClickZoom = new FakeHandler();
  touchZoomRotate = new FakeTouchZoomRotateHandler();
  touchPitch = new FakeHandler();
  get interactive() {
    return [this.dragPan, this.scrollZoom, this.boxZoom, this.keyboard, this.doubleClickZoom, this.touchZoomRotate].every((h) => h.enabled);
  }
  get canTilt3D() {
    return this.dragRotate.enabled && this.touchPitch.enabled;
  }
  // Every easeTo call, in order (the drift and 3D pitch changes), and the number of stop() calls.
  // easeTo does not move center/zoom on the fake camera (a test moves them with jumpTo), but
  // updates pitch and bearing when provided.
  eases: { center?: [number, number]; zoom?: number; pitch?: number; bearing?: number; duration?: number; easing?: (t: number) => number; essential?: boolean }[] = [];
  stops = 0;
  easeTo(o: { center?: [number, number]; zoom?: number; pitch?: number; bearing?: number; duration?: number; easing?: (t: number) => number; essential?: boolean }) {
    this.eases.push(o);
    if (o.pitch != null) this.pitch = o.pitch;
    if (o.bearing != null) this.bearing = o.bearing;
    return this;
  }
  stop() {
    this.stops++;
    return this;
  }
  private canvas = { style: {} as Record<string, string> };
  private center = { lng: 0, lat: 0 };
  private zoom = 0;
  private pitch = 0;
  private bearing = 0;

  constructor(options: Record<string, unknown>) {
    if (mapMock.failCreate) throw new Error("WebGL2 is required to display this map.");
    this.options = options;
    const c = options.center as [number, number] | undefined;
    if (c) this.center = { lng: c[0], lat: c[1] };
    this.zoom = (options.zoom as number | undefined) ?? 0;
    this.pitch = (options.pitch as number | undefined) ?? 0;
    this.bearing = (options.bearing as number | undefined) ?? 0;
    const interactive = options.interactive !== false;
    for (const h of [this.dragPan, this.scrollZoom, this.boxZoom, this.keyboard, this.doubleClickZoom, this.touchZoomRotate]) {
      h.enabled = interactive;
    }
    this.dragRotate.enabled = Boolean(options.dragRotate ?? interactive);
    this.touchPitch.enabled = Boolean(options.touchPitch ?? interactive);
    if (!this.dragRotate.enabled) this.touchZoomRotate.rotationEnabled = false;
    const style = options.style as { sources?: Record<string, { data?: unknown }>; layers?: Record<string, unknown>[] } | undefined;
    if (style?.sources) {
      for (const [id, spec] of Object.entries(style.sources)) {
        this.addSource(id, spec);
      }
    }
    if (style?.layers) {
      for (const layer of style.layers) {
        this.layers.set(String(layer.id), layer);
      }
    }
    mapMock.maps.push(this);
  }
  on(event: string, a: string | Handler, b?: Handler) {
    const fn = (typeof a === "function" ? a : b) as Handler;
    const layer = typeof a === "string" ? a : undefined;
    this.handlers.push({ event, layer, fn });
    if (event === "load" || event === "style.load") fn();
    return this;
  }
  once(event: string, fn: Handler) {
    return this.on(event, fn);
  }
  off(event: string, a: string | Handler, b?: Handler) {
    const fn = typeof a === "function" ? a : b;
    this.handlers = this.handlers.filter((h) => !(h.event === event && h.fn === fn));
    return this;
  }
  // fire calls every handler of an event (a test's "click on the map").
  fire(event: string, ev: unknown = {}) {
    for (const h of this.handlers.filter((x) => x.event === event)) h.fn(ev);
  }
  addControl(control: { onAdd?: (m: unknown) => HTMLElement }, position?: string) {
    const element = control.onAdd ? control.onAdd(this) : null;
    this.controls.push({ control, position, element });
    return this;
  }
  removeControl(control: { onRemove?: (m: unknown) => void }) {
    control.onRemove?.(this);
    this.controls = this.controls.filter((c) => c.control !== control);
    return this;
  }
  addSource(id: string, spec: { data?: unknown }) {
    const src = { spec, data: spec.data, setData: (d: unknown) => { src.data = d; } };
    this.sources.set(id, src);
  }
  getSource(id: string) {
    return this.sources.get(id);
  }
  removeSource(id: string) {
    this.sources.delete(id);
  }
  // The ids of every layer ever added and removed, in order (a test proves a layer was never
  // removed and added again).
  addedLayers: string[] = [];
  removedLayers: string[] = [];
  addLayer(layer: Record<string, unknown>, before?: string) {
    this.addedLayers.push(String(layer.id));
    const entries = [...this.layers];
    const at = before === undefined ? -1 : entries.findIndex(([id]) => id === before);
    entries.splice(at < 0 ? entries.length : at, 0, [String(layer.id), layer]);
    this.layers = new Map(entries);
  }
  getLayersOrder() {
    return [...this.layers.keys()];
  }
  getLayer(id: string) {
    return this.layers.get(id);
  }
  moveLayer(id: string) {
    const layer = this.layers.get(id);
    if (!layer) return;
    this.layers.delete(id);
    this.layers.set(id, layer);
  }
  removeLayer(id: string) {
    this.removedLayers.push(id);
    this.layers.delete(id);
  }
  setLayoutProperty(id: string, key: string, value: unknown) {
    this.layout.set(id, { ...(this.layout.get(id) ?? {}), [key]: value });
  }
  // Every setPaintProperty call, in order. The layer's recorded paint takes the value.
  paintSets: { id: string; prop: string; value: unknown }[] = [];
  setPaintProperty(id: string, prop: string, value: unknown) {
    this.paintSets.push({ id, prop, value });
    const layer = this.layers.get(id);
    if (layer) layer.paint = { ...((layer.paint as Record<string, unknown> | undefined) ?? {}), [prop]: value };
  }

  setFilter(id: string, filter: unknown) {
    this.filters.set(id, filter);
  }
  hasImage(id: string) {
    return this.images.has(id);
  }
  addImage(id: string, image: unknown) {
    this.images.set(id, image);
  }
  project([lng, lat]: [number, number]) {
    return { x: lng, y: lat };
  }
  queryRenderedFeatures() {
    return [];
  }
  getCanvas() {
    return this.canvas;
  }
  getContainer() {
    return (this.options.container as HTMLElement) ?? document.createElement("div");
  }
  getCenter() {
    return this.center;
  }
  getZoom() {
    return this.zoom;
  }
  getPitch() {
    return this.pitch;
  }
  setPitch(pitch: number) {
    this.pitch = pitch;
    return this;
  }
  getBearing() {
    return this.bearing;
  }
  setBearing(bearing: number) {
    this.bearing = bearing;
    return this;
  }
  // The last fitBounds call (bounds and options), or null.
  fitted: { bounds: [[number, number], [number, number]]; options: unknown } | null = null;
  fitBounds(bounds: [[number, number], [number, number]], options?: unknown) {
    this.fitted = { bounds, options };
    this.center = { lng: (bounds[0][0] + bounds[1][0]) / 2, lat: (bounds[0][1] + bounds[1][1]) / 2 };
    return this;
  }
  // getBounds gives a box around the center: 360 / 2^(zoom + 1) degrees east and west, half of
  // that north and south.
  getBounds() {
    const { lng, lat } = this.center;
    const d = 360 / 2 ** (this.zoom + 1);
    return { getWest: () => lng - d, getSouth: () => lat - d / 2, getEast: () => lng + d, getNorth: () => lat + d / 2, contains: ([x, y]: [number, number]) => Math.abs(x - lng) <= d && Math.abs(y - lat) <= d / 2 };
  }
  jumpTo(o: { center?: [number, number]; zoom?: number; pitch?: number; bearing?: number }) {
    if (o.center) this.center = { lng: o.center[0], lat: o.center[1] };
    if (o.zoom != null) this.zoom = o.zoom;
    if (o.pitch != null) this.pitch = o.pitch;
    if (o.bearing != null) this.bearing = o.bearing;
  }
  isStyleLoaded() {
    return true;
  }
  resizes = 0;
  resize() {
    this.resizes++;
    return this;
  }
  remove() {
    this.removed = true;
  }
  // controlsOf lists the recorded controls that are instances of a fake control class.
  controlsOf<T>(cls: new (...a: never[]) => T): T[] {
    return this.controls.map((c) => c.control).filter((c): c is T => c instanceof cls);
  }
}

export class FakeMarker {
  options: Record<string, unknown>;
  lngLat: { lng: number; lat: number } = { lng: 0, lat: 0 };
  handlers: { event: string; fn: Handler }[] = [];
  onMap = false;
  private element: HTMLElement;
  constructor(options: Record<string, unknown> = {}) {
    this.options = options;
    this.element = (options.element as HTMLElement) ?? document.createElement("div");
    mapMock.markers.push(this);
  }
  setLngLat(ll: [number, number] | { lng: number; lat: number }) {
    this.lngLat = Array.isArray(ll) ? { lng: ll[0], lat: ll[1] } : ll;
    return this;
  }
  getLngLat() {
    return this.lngLat;
  }
  addTo() {
    this.onMap = true;
    return this;
  }
  on(event: string, fn: Handler) {
    this.handlers.push({ event, fn });
    return this;
  }
  getElement() {
    return this.element;
  }
  remove() {
    this.onMap = false;
    return this;
  }
  get draggable() {
    return this.options.draggable === true;
  }
}

export class FakePopup {
  html = "";
  constructor() {
    mapMock.popups.push(this);
  }
  setLngLat() {
    return this;
  }
  setHTML(html: string) {
    this.html = html;
    return this;
  }
  addTo() {
    return this;
  }
  remove() {
    return this;
  }
}

export class FakeNavigationControl {
  constructor(public options: unknown = {}) {}
}
export class FakeAttributionControl {
  constructor(public options: { compact?: boolean } = {}) {}
}

export const mapMock = {
  // The worker URL given to setWorkerUrl (useBaseMap sets it once, when the module loads).
  workerUrl: "",
  // Protocols registered via addProtocol (ensurePmtilesProtocol registers "pmtiles" once).
  protocols: new Map<string, unknown>(),
  // true: `new Map` throws, like a browser without WebGL.
  failCreate: false,
  maps: [] as FakeMap[],
  markers: [] as FakeMarker[],
  popups: [] as FakePopup[],
  reset() {
    mapMock.failCreate = false;
    mapMock.maps.length = 0;
    mapMock.markers.length = 0;
    mapMock.popups.length = 0;
  },
  // last returns the newest map (most tests mount one).
  last(): FakeMap {
    const m = mapMock.maps[mapMock.maps.length - 1];
    if (!m) throw new Error("no map was created");
    return m;
  },
};

const fake = {
  Map: FakeMap,
  Marker: FakeMarker,
  Popup: FakePopup,
  NavigationControl: FakeNavigationControl,
  AttributionControl: FakeAttributionControl,
  setWorkerUrl(url: string) {
    mapMock.workerUrl = url;
  },
  addProtocol(scheme: string, fn: unknown) {
    mapMock.protocols.set(scheme, fn);
  },
  removeProtocol(scheme: string) {
    mapMock.protocols.delete(scheme);
  },
};

// The module shape vi.mock returns: the default export and the named classes.
export const maplibreModule = { default: fake, ...fake };
