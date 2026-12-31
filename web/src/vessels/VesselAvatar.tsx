import { vesselPhotoUrl, type VesselMode } from "./photoUrl";

/** The boat drawing, in a 24 by 24 box. */
export const BOAT_PATH = "M3 15h18l-2 4H5l-2-4zm9-11v9h7l-7-9zm-2 2L5 13h5V6z";

const SIZES = { sm: "h-10 w-10", md: "h-16 w-16", lg: "h-40 w-40" } as const;

/** THE picture of a vessel: its profile photo, or a boat placeholder. Nothing else draws one. */
export function VesselAvatar({
  vessel,
  mode,
  size = "md",
}: {
  vessel: { id: string; name: string; heroPhotoId?: string | null };
  mode: VesselMode;
  size?: keyof typeof SIZES;
}) {
  const cls = `${SIZES[size]} shrink-0 rounded-lg object-cover bg-slate-100`;
  const name = vessel.name || "this vessel";
  if (vessel.heroPhotoId) {
    return <img src={vesselPhotoUrl(mode, vessel.id, vessel.heroPhotoId, "thumb")} alt={`Photo of ${name}`} className={cls} />;
  }
  return (
    <div role="img" aria-label={`No photo of ${name}`} className={`${cls} flex items-center justify-center text-slate-300`}>
      <svg viewBox="0 0 24 24" className="h-1/2 w-1/2" fill="currentColor" aria-hidden="true">
        <path d={BOAT_PATH} />
      </svg>
    </div>
  );
}
