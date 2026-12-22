import { useEffect, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { PhotoDropzone } from "../ui/PhotoDropzone";
import { MessageComposer } from "../messages/MessageComposer";
import type { VesselMode } from "./photoUrl";
import { usePhotoDraftUploads } from "./usePhotoDraftUploads";
import { PhotoDraftUploads } from "./PhotoDraftUploads";

type VesselThread = components["schemas"]["VesselThread"];

/** The Logbook stages private attachments in the background. Only Send publishes them. */
export function VesselComposer({
  thread,
  mode,
  vesselId,
  onSent,
  onPhotosUploaded,
}: {
  thread: VesselThread;
  mode: VesselMode;
  vesselId: string;
  onSent: () => void;
  onPhotosUploaded?: () => void;
}) {
  const flash = useFlash();
  const asAdmin = mode === "admin";
  const [body, setBody] = useState("");
  const [asksReply, setAsksReply] = useState(false);
  const [notifyEmail, setNotifyEmail] = useState(true);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const uploads = usePhotoDraftUploads(mode, vesselId, thread.canSend);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);

  function addPhotos(files: File[]) {
    setError(uploads.add(files));
  }

  async function send() {
    if (!thread.canSend || sending || uploads.waiting) return;
    const attempt = uploads.beginSend();
    if (!attempt) return;
    setSending(true);
    setError(null);
    let success = false;
    try {
      const photoDraftIds = attempt.ids;
      const onError = (_status: number, data?: unknown) => {
        setError(serverMessage(data) ?? "The message was not sent. Try again.");
        return true; // the reason shows inline above the button

      };
      const res = asAdmin
        ? await apiCall(
            () =>
              api.POST("/admin/vessels/{id}/messages", {
                params: { path: { id: vesselId } },
                body: { body: body.trim(), photoDraftIds, asksReply, ...(typeof thread.emailAvailable === "boolean" ? { notifyEmail: thread.emailAvailable && notifyEmail } : {}) },
              }),
            { flash, success: "Message sent.", onError },
          )
        : await apiCall(
            () => api.POST("/vessels/{id}/messages", { params: { path: { id: vesselId } }, body: { body: body.trim(), photoDraftIds } }),
            { flash, success: "Reply sent.", onError },
          );
      success = res.response.ok;
      if (success && mounted.current) {
        setBody("");
        setAsksReply(false);
        setNotifyEmail(true);
        onSent();
        if (photoDraftIds.length) onPhotosUploaded?.();
      }
    } finally {
      uploads.finishSend(attempt.token, success);
      if (mounted.current) setSending(false);
    }
  }

  const empty = body.trim() === "" && uploads.items.length === 0;
  const disabled = !thread.canSend || empty || uploads.waiting || sending;
  const label = asAdmin ? `Send to ${thread.ownerName || "the owner"}` : "Send reply";

  return (
    <MessageComposer
      groupLabel={asAdmin ? "Write to the owner" : "Reply"}
      recipient={asAdmin ? thread.ownerName || "the owner" : "the harbormaster"}
      about={thread.vesselName}
      body={body}
      onBodyChange={setBody}
      onSend={() => void send()}
      sendLabel={label}
      sending={sending}
      disabled={disabled}
      disabledReason={!thread.canSend ? thread.cannotSendReason || "You cannot send a message to this vessel's owner." : undefined}
      askReply={asAdmin ? { checked: asksReply, onChange: setAsksReply, label: "Ask the owner to reply" } : undefined}
      note={asAdmin ? typeof thread.emailAvailable === "boolean"
        ? "Photos you add go with it."
        : "Photos you send are shared with the owner and emailed to them." : "Your reply goes to the harbormaster in the app."}
      channels={asAdmin && typeof thread.emailAvailable === "boolean" ? <div className="flex flex-wrap gap-4 text-sm text-slate-700">
        <label className="flex items-center gap-2"><input type="checkbox" checked disabled />In app</label>
        <label className="flex items-center gap-2"><input type="checkbox" checked={thread.emailAvailable && notifyEmail} disabled={!thread.emailAvailable || sending} onChange={(event) => setNotifyEmail(event.target.checked)} />Email{!thread.emailAvailable && " · unavailable"}</label>
        <label className="flex items-center gap-2"><input type="checkbox" checked={false} disabled />SMS · not set up</label>
      </div> : undefined}
      error={error}
      attachments={<>
        <PhotoDraftUploads items={uploads.items} disabled={sending} onCancel={uploads.cancel} onRemove={uploads.remove} onRetry={uploads.retry} />
        <PhotoDropzone compact disabled={!thread.canSend || sending} inputLabel="Add photos to the message" onFiles={addPhotos} onError={setError} />
        {uploads.status && <p role="status" className="text-xs text-slate-600">{uploads.status}</p>}
      </>}
    />
  );
}
