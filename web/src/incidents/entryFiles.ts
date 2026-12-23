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
