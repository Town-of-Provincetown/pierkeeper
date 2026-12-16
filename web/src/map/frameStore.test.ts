import { describe, it, expect, vi } from "vitest";
import { FrameStore, sameOptions, type FrameMapOptions } from "./frameStore";

// The store tells the frame to render only when a page's options changed (map/useFrameMap.ts
// calls setOptions after every render of the page).
describe("FrameStore options", () => {
  const data = { settings: {} } as FrameMapOptions["data"];
  const onPick = () => {};
  const options = (): FrameMapOptions => ({ identity: "anon", brand: "#0f172a", data, onPick, pin: { lng: -70, lat: 42, radiusM: 15, valid: true }, focus: { lng: -70, lat: 42 }, start: { center: [-70, 42], zoom: 6 } });

  it("does not notify for options equal to the last ones", () => {
    const store = new FrameStore();
    const token = Symbol("page");
    const heard = vi.fn();
    store.subscribe(heard);
    store.setOptions(token, options(), "provincetown");
    expect(heard).toHaveBeenCalledTimes(1);
    // New objects with the same values (a render of the page): no change.
    store.setOptions(token, options(), "provincetown");
    expect(heard).toHaveBeenCalledTimes(1);
    // A moved pin is a change.
    store.setOptions(token, { ...options(), pin: { lng: -70.1, lat: 42, radiusM: 15, valid: true } }, "provincetown");
    expect(heard).toHaveBeenCalledTimes(2);
    // The same options for another town are a change.
    store.setOptions(token, { ...options(), pin: { lng: -70.1, lat: 42, radiusM: 15, valid: true } }, "truro");
    expect(heard).toHaveBeenCalledTimes(3);
    expect(store.getSnapshot().town).toBe("truro");
  });

  it("compares each value by identity, and the pin, the focus and the start view by their fields", () => {
    expect(sameOptions(options(), options())).toBe(true);
    expect(sameOptions(options(), { ...options(), data: { settings: {} } as FrameMapOptions["data"] })).toBe(false);
    expect(sameOptions(options(), { ...options(), onPick: undefined })).toBe(false);
    expect(sameOptions(options(), { ...options(), onPick: () => {} })).toBe(false);
    expect(sameOptions(options(), { ...options(), start: { center: [-71, 42], zoom: 6 } })).toBe(false);
    expect(sameOptions(options(), { ...options(), focus: null })).toBe(false);
    expect(sameOptions(options(), { ...options(), drift: true })).toBe(false);
  });

  it("compares bbox flyTo options by fields and notifies on each new seq", () => {
    const base: FrameMapOptions = {
      ...options(),
      flyTo: {
        bbox: [-70.22, 42.02, -70.14, 42.08],
        padding: { top: 96, right: 48, bottom: 48, left: 420 },
        maxZoom: 12,
        seq: 1,
      },
    };
    expect(
      sameOptions(base, {
        ...options(),
        flyTo: {
          bbox: [-70.22, 42.02, -70.14, 42.08],
          padding: { top: 96, right: 48, bottom: 48, left: 420 },
          maxZoom: 12,
          seq: 1,
        },
      }),
    ).toBe(true);
    expect(
      sameOptions(base, {
        ...options(),
        flyTo: {
          bbox: [-70.22, 42.02, -70.14, 42.08],
          padding: { top: 96, right: 48, bottom: 48, left: 420 },
          maxZoom: 12,
          seq: 2,
        },
      }),
    ).toBe(false);
  });

  it("keeps host attached in persistentHost across page attach/detach and falls back to hostOptions", () => {
    const store = new FrameStore();
    const park = document.createElement("div");
    const pageSlot = document.createElement("div");
    const persistentHost = document.createElement("div");
    store.setPark(park);

    const pageToken = Symbol("page");
    const hostToken = Symbol("host");
    const hostOpts: FrameMapOptions = { identity: "admin", brand: "#0ea5e9", layers: "harbor", controlsHidden: false };
    const pageOpts: FrameMapOptions = { identity: "admin", brand: "#0ea5e9", data, focus: { lng: -70, lat: 42 } };

    store.attachHost(persistentHost);
    expect(store.hasPersistentHost()).toBe(true);
    expect(store.getSnapshot().attached).toBe(true);
    expect(persistentHost.contains(store.host)).toBe(true);

    store.setHostOptions(hostOpts, "provincetown", hostToken);
    expect(store.getEffectiveOptions()).toEqual(hostOpts);
    expect(store.getSnapshot().town).toBe("provincetown");

    // Mounting page overlays pageOptions while inheriting host controlsHidden.
    store.attach(pageSlot);
    store.setOptions(pageToken, pageOpts, "provincetown");
    expect(store.getEffectiveOptions()).toEqual({ ...pageOpts, controlsHidden: false });
    expect(persistentHost.contains(store.host)).toBe(true);
    expect(park.contains(store.host)).toBe(false);

    // Toggling Full down on host propagates controlsHidden through getEffectiveOptions.
    store.setHostOptions({ ...hostOpts, controlsHidden: true }, "provincetown", hostToken);
    expect(store.getEffectiveOptions()).toEqual({ ...pageOpts, controlsHidden: true });

    // Unmounting page never detaches or parks host while persistentHost is active.
    store.detach(pageSlot);
    store.clearOptions(pageToken);
    expect(store.getSnapshot().attached).toBe(true);
    expect(store.getSnapshot().town).toBe("provincetown");
    expect(store.getEffectiveOptions()).toEqual({ ...hostOpts, controlsHidden: true });
    expect(persistentHost.contains(store.host)).toBe(true);
    expect(park.contains(store.host)).toBe(false);

    // Removing persistentHost falls back to park when no page slot is attached.
    store.attachHost(null);
    store.setHostOptions(null, null, hostToken);
    expect(store.hasPersistentHost()).toBe(false);
    expect(store.getSnapshot().attached).toBe(false);
    expect(store.getEffectiveOptions()).toBeNull();
    expect(park.contains(store.host)).toBe(true);
  });
});
