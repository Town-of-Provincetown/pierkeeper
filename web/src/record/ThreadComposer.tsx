import { useState } from "react";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall } from "../lib/apiCall";
import { MessageComposer } from "../messages/MessageComposer";

// ThreadComposer is the reply box of a record's conversation. One box, two contexts:
//   personal — the applicant writes to the harbormaster (POST /applications/{id}/messages).
//   admin    — the harbormaster sends a message, or asks for information, which also puts the
//              record in awaiting_applicant (POST /admin/applications/{id}/messages | request-info).
export function ThreadComposer({
  mode,
  applicationId,
  emphasize = false,
  onPosted,
}: {
  mode: "personal" | "admin";
  applicationId: string;
  emphasize?: boolean;
  onPosted: () => void;
}) {
  const flash = useFlash();
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [asksReply, setAsksReply] = useState(false);
  const admin = mode === "admin";

  async function post(kind: "message" | "request-info") {
    const body = draft.trim();
    if (!body) {
      flash.error(kind === "request-info" ? "Write what you need from the applicant first." : "Write a message first.");
      return;
    }
    const done = () => {
      setDraft("");
      setAsksReply(false);
      onPosted();
    };
    setBusy(true);
    const path = { params: { path: { id: applicationId } }, body: { body } };
    if (!admin) {
      await apiCall(() => api.POST("/applications/{id}/messages", path), {
        flash,
        success: "Message sent to the harbormaster.",
        onSuccess: done,
      });
    } else if (kind === "request-info") {
      await apiCall(() => api.POST("/admin/applications/{id}/request-info", path), {
        flash,
        success: "Requested more info — the applicant has been notified.",
        errors: { 409: "Can't request info from the current status." },
        onSuccess: done,
      });
    } else {
      await apiCall(() => api.POST("/admin/applications/{id}/messages", path), {
        flash,
        success: "Message sent.",
        onSuccess: done,
      });
    }
    setBusy(false);
  }

  return (
    <MessageComposer
      tideline
      recipient={admin ? "the applicant" : "the harbormaster"}
      body={draft}
      onBodyChange={setDraft}
      emphasize={emphasize}
      sending={busy}
      placeholder={admin ? "Write a message to the applicant…" : "Reply to the harbormaster…"}
      bodyLabel={admin ? "Message to the applicant" : "Message to the harbormaster"}
      askReply={admin ? { checked: asksReply, onChange: setAsksReply } : undefined}
      note={
        admin
          ? asksReply
            ? "Sets status to Awaiting applicant and notifies the applicant through the permit workflow."
            : "The applicant receives the existing permit notification."
          : "Your reply goes to the harbormaster in the app."
      }
      onSend={() => void post(admin && asksReply ? "request-info" : "message")}
    />
  );
}
