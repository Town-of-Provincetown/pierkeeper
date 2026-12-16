import type { Page, Route } from "@playwright/test";

// Valid 1x1 transparent RGBA PNG (IHDR colorType=6, IDAT 5-byte scanline [0,0,0,0,0]).
export const PNG_1X1_TRANSPARENT = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAC0lEQVQI12NgAAIAAAUAAeImBZsAAAAASUVORK5CYII=",
  "base64",
);

const PMTILES_ETAG = '"console-v2-stub-pmtiles-v3"';

const CACHED_GLYPH_PATHS = new Set([
  "/fonts/Noto Sans Regular/0-255.pbf",
  "/fonts/Noto Sans Regular/256-511.pbf",
  "/fonts/Noto Sans Regular/8192-8447.pbf",
]);

/**
 * Builds a minimal 128-byte empty PMTiles v3 archive with valid world bounds [-180, -85, 180, 85]
 * and a 1-byte empty root directory (0x00) so pmtiles@4.5.0 and MapLibre render chart mode
 * cleanly offline without falling back to Esri satellite or logging bounds/magic errors.
 */
export function buildEmptyPmtilesArchive(): Buffer {
  const buf = Buffer.alloc(128, 0);
  // Magic ("PMTiles") + specVersion (3)
  buf.write("PMTiles", 0, "ascii");
  buf.writeUInt8(3, 7);
  // Root directory at offset 127, length 1
  buf.writeBigUInt64LE(127n, 8);
  buf.writeBigUInt64LE(1n, 16);
  // Internal compression = None (1), Tile compression = None (1), Tile type = MVT (1)
  buf.writeUInt8(1, 97);
  buf.writeUInt8(1, 98);
  buf.writeUInt8(1, 99);
  // Zoom bounds 0..16
  buf.writeUInt8(0, 100);
  buf.writeUInt8(16, 101);
  // Lon/Lat bounds in 1e7 fixed-point: [-180, -85, 180, 85]
  buf.writeInt32LE(-180_0000000, 102);
  buf.writeInt32LE(-85_0000000, 106);
  buf.writeInt32LE(180_0000000, 110);
  buf.writeInt32LE(85_0000000, 114);
  // Center zoom/lon/lat (Provincetown Harbor)
  buf.writeUInt8(14, 118);
  buf.writeInt32LE(-70_1865000, 119);
  buf.writeInt32LE(42_0495000, 123);
  // Root directory: varint numEntries = 0
  buf.writeUInt8(0x00, 127);
  return buf;
}

export const EMPTY_PMTILES_ARCHIVE = buildEmptyPmtilesArchive();

async function handlePmtilesRoute(route: Route): Promise<void> {
  const req = route.request();
  const method = req.method().toUpperCase();
  const total = EMPTY_PMTILES_ARCHIVE.length;

  if (method === "HEAD") {
    await route.fulfill({
      status: 200,
      headers: {
        "content-type": "application/vnd.pmtiles",
        "accept-ranges": "bytes",
        "content-length": String(total),
        etag: PMTILES_ETAG,
      },
      body: Buffer.alloc(0),
    });
    return;
  }

  const rangeHeader = req.headers()["range"];
  if (rangeHeader) {
    const match = /^bytes=(\d+)-(\d*)$/i.exec(rangeHeader.trim());
    if (match) {
      const start = Number(match[1]);
      const rawEnd = match[2] === "" ? total - 1 : Number(match[2]);
      const end = Math.min(rawEnd, total - 1);
      if (Number.isNaN(start) || Number.isNaN(end) || start >= total || start > end) {
        await route.fulfill({
          status: 416,
          headers: {
            "content-range": `bytes */${total}`,
            "accept-ranges": "bytes",
            etag: PMTILES_ETAG,
          },
          body: Buffer.alloc(0),
        });
        return;
      }
      const slice = EMPTY_PMTILES_ARCHIVE.subarray(start, end + 1);
      await route.fulfill({
        status: 206,
        headers: {
          "content-type": "application/vnd.pmtiles",
          "accept-ranges": "bytes",
          "content-range": `bytes ${start}-${end}/${total}`,
          "content-length": String(slice.length),
          etag: PMTILES_ETAG,
        },
        body: slice,
      });
      return;
    }
  }

  await route.fulfill({
    status: 200,
    headers: {
      "content-type": "application/vnd.pmtiles",
      "accept-ranges": "bytes",
      "content-length": String(total),
      etag: PMTILES_ETAG,
    },
    body: EMPTY_PMTILES_ARCHIVE,
  });
}

async function fulfillTransparentPng(route: Route): Promise<void> {
  await route.fulfill({
    status: 200,
    contentType: "image/png",
    body: PNG_1X1_TRANSPARENT,
  });
}

async function handleFontGlyphRoute(route: Route): Promise<void> {
  const url = new URL(route.request().url());
  let decodedPath = url.pathname;
  try {
    decodedPath = decodeURIComponent(url.pathname);
  } catch {
    // Keep raw pathname if malformed encoding
  }
  if (CACHED_GLYPH_PATHS.has(decodedPath)) {
    await route.continue();
    return;
  }
  await route.fulfill({
    status: 200,
    contentType: "application/x-protobuf",
    body: Buffer.alloc(0),
  });
}

/**
 * Installs offline asset/tile/glyph stubs for MapLibre (PMTiles, external raster tiles,
 * surveyed depth/sonar raster tiles, and missing Unicode glyph PBF ranges).
 */
export async function installAssetStubs(page: Page): Promise<void> {
  await page.route("**/tiles/*.pmtiles", handlePmtilesRoute);
  await page.route("https://tile.openstreetmap.org/**", fulfillTransparentPng);
  await page.route("https://server.arcgisonline.com/**", fulfillTransparentPng);
  await page.route("**/api/v1/map/depth-tiles/**", fulfillTransparentPng);
  await page.route("**/api/v1/map/sonar-tiles/**", fulfillTransparentPng);
  await page.route("**/fonts/**/*.pbf", handleFontGlyphRoute);
}
