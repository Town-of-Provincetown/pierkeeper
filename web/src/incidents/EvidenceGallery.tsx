import { formatFileSize } from "./labels";
import type { LogEntry } from "./types";

export function EvidenceGallery({ attachments }: { attachments: LogEntry["attachments"] }) {
  if (attachments.length === 0) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-2">
      {attachments.map((att) => {
        const href = att.downloadUrl ?? undefined;
        return (
          <div
            key={att.id}
            className="flex items-center gap-2 rounded-lg border border-tideline-line bg-tideline-deep p-2 text-xs"
          >
            {att.kind === "photo" && (att.thumbUrl || href) && (
              <a
                href={href}
                target="_blank"
                rel="noreferrer"
                className="block h-12 w-16 shrink-0 overflow-hidden rounded border border-tideline-line bg-tideline-fog"
              >
                <img
                  src={att.thumbUrl || href}
                  alt={att.caption || att.originalFilename || "Evidence photo"}
                  className="h-full w-full object-cover"
                />
              </a>
            )}
            <div className="min-w-0">
              {href ? (
                <a
                  href={href}
                  target="_blank"
                  rel="noreferrer"
                  className="block truncate font-medium text-tideline-abyss underline hover:text-tideline-magenta-hover"
                >
                  {att.caption || att.originalFilename || "Evidence file"}
                </a>
              ) : (
                <span className="block truncate font-medium text-tideline-abyss">
                  {att.caption || att.originalFilename || "Evidence file"}
                </span>
              )}
              <div className="text-tideline-muted">
                {att.evidenceTag ? `${att.evidenceTag} · ` : ""}
                {formatFileSize(att.sizeBytes)}
                {att.collectedByName ? ` · ${att.collectedByName}` : ""}
              </div>
              {att.collectedLocation && (
                <div className="text-tideline-muted">Collected at {att.collectedLocation}</div>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}
