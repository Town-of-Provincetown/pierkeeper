import { apiPath } from "../lib/appBase";

/**
 * PersonAvatar is THE picture of a person: their profile photo, or their initials on the
 * municipality's color. The photo's URL is in the viewer's own area (convention #20):
 * `/me/photo/image` for the person, `/admin/users/{id}/photo/image` for the harbormaster.
 * `photoUpdatedAt` is part of the URL, so a new photo is never served from the old cache.
 */
export function personPhotoUrl(mode: "personal" | "admin", memberId: string | null, photoUpdatedAt: string | null | undefined): string | null {
  if (!photoUpdatedAt) return null;
  const base = apiPath(mode === "admin" ? `/admin/users/${memberId ?? ""}/photo/image` : "/me/photo/image");
  return `${base}?size=thumb&v=${encodeURIComponent(photoUpdatedAt)}`;
}

export function initialsOf(name: string): string {
  return (
    name
      .split(/[\s@.]+/)
      .filter(Boolean)
      .slice(0, 2)
      .map((w) => w[0]?.toUpperCase())
      .join("") || "?"
  );
}

function parseBrandRgb(brand: string): [number, number, number] | null {
  const s = brand.trim();
  const hex6 = /^#([0-9a-f]{6})$/i.exec(s);
  if (hex6) {
    const n = parseInt(hex6[1], 16);
    return [(n >> 16) & 0xff, (n >> 8) & 0xff, n & 0xff];
  }
  const hex3 = /^#([0-9a-f]{3})$/i.exec(s);
  if (hex3) {
    const [r, g, b] = hex3[1].split("").map((c) => parseInt(c + c, 16));
    return [r, g, b];
  }
  const rgbMatch = /^rgba?\(\s*([\d.]+)\s*[,\s]\s*([\d.]+)\s*[,\s]\s*([\d.]+)/i.exec(s);
  if (rgbMatch) {
    const r = Math.max(0, Math.min(255, Number(rgbMatch[1])));
    const g = Math.max(0, Math.min(255, Number(rgbMatch[2])));
    const b = Math.max(0, Math.min(255, Number(rgbMatch[3])));
    if (Number.isFinite(r) && Number.isFinite(g) && Number.isFinite(b)) {
      return [r, g, b];
    }
  }
  return null;
}

function relativeLuminance(rgb: [number, number, number]): number {
  const linear = (c: number) => {
    const s = c / 255;
    return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * linear(rgb[0]) + 0.7152 * linear(rgb[1]) + 0.0722 * linear(rgb[2]);
}

const ABYSS_LUMINANCE = relativeLuminance([0x0d, 0x1b, 0x1e]);

/** Returns `#FFFFFF` or Tideline Abyss (`#0D1B1E`) depending on which gives higher contrast over `brand`. */
export function avatarTextColor(brand: string): "#FFFFFF" | "#0D1B1E" {
  const rgb = parseBrandRgb(brand);
  if (!rgb) return "#FFFFFF";
  const bgL = relativeLuminance(rgb);
  const whiteContrast = 1.05 / (bgL + 0.05);
  const abyssContrast = (Math.max(bgL, ABYSS_LUMINANCE) + 0.05) / (Math.min(bgL, ABYSS_LUMINANCE) + 0.05);
  return abyssContrast > whiteContrast ? "#0D1B1E" : "#FFFFFF";
}

const SIZES = { sm: "h-8 w-8 text-xs", md: "h-12 w-12 text-base", lg: "h-28 w-28 text-3xl" } as const;

export function PersonAvatar({
  name,
  photoUrl,
  brand,
  size = "md",
}: {
  name: string;
  photoUrl: string | null;
  brand: string;
  size?: keyof typeof SIZES;
}) {
  const cls = `${SIZES[size]} shrink-0 rounded-full`;
  if (photoUrl) {
    return <img src={photoUrl} alt={`Photo of ${name}`} className={`${cls} object-cover bg-slate-100`} />;
  }
  return (
    <span
      role="img"
      aria-label={`No photo of ${name}`}
      className={`${cls} flex items-center justify-center font-semibold`}
      style={{ background: brand, color: avatarTextColor(brand) }}
    >
      {initialsOf(name)}
    </span>
  );
}
