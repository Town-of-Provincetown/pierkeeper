import type { Stroke } from "../feedback/ImageAnnotator";
import type { UploadOptions } from "../lib/uploadForm";

/** The limits of the server (attachments.MaxFileBytes, maxEvidenceFilesPerEntry). */
export const ENTRY_FILE_MAX_BYTES = 100 * 1024 * 1024;
export const ENTRY_MAX_FILES = 10;

/** A large file on a slow connection needs more time than a photo. */
export const ENTRY_UPLOAD: UploadOptions = { timeoutMs: 15 * 60 * 1000, item: "file" };

/** The reason the server would refuse this file, or null. A file can have any type. */
export function entryFileError(file: File): string | null {
  if (file.size > ENTRY_FILE_MAX_BYTES) return `${file.name} is larger than 100 MB.`;
  if (file.size === 0) return `${file.name} is empty.`;
  return null;
}

/** Splits a choice of files into the ones to keep and the reasons for the others. */
export function checkEntryFiles(files: File[], folder = false): { good: File[]; problem: string } {
  const problems = files.map(entryFileError).filter((p): p is string => p !== null);
  if (folder) problems.push("A folder cannot be added. Drop the files in it.");
  return { good: files.filter((f) => !entryFileError(f)), problem: problems.join(" ") };
}

/** One chosen file. `marked` is the copy with the drawing. The original never changes. */
export type ChosenFile = { file: File; strokes: Stroke[]; marked?: File };

/** The server makes a picture only from these types, at most 20 MB (attachments.MaxImageBytes). */
export function canDrawOn(file: File): boolean {
  return ["image/jpeg", "image/png", "image/webp"].includes(file.type) && file.size <= 20 * 1024 * 1024;
}

/** The name of the copy with the drawing: "dock.jpg" gives "dock (marked).png". */
export function markedName(name: string): string {
  return `${name.replace(/\.[^.]+$/, "")} (marked).png`;
}

/** Every file to upload. A photo with a drawing sends the original and then the marked copy. */
export function filesToSend(chosen: ChosenFile[]): File[] {
  return chosen.flatMap((c) => (c.marked ? [c.file, c.marked] : [c.file]));
}
