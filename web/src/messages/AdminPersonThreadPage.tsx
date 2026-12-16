import { useEffect, useState } from "react";
import { useParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { formatMoment } from "../lib/format";
import { actionItemsChanged } from "../nav/useActionItems";
import { PageShell } from "../ui/PageShell";
import { Card } from "../ui/Card";
import { MessageComposer } from "./MessageComposer";
import { Paragraphs } from "./Paragraphs";

type PersonThread = components["schemas"]["PersonThread"];
type PersonMessage = components["schemas"]["PersonMessage"];

export default function AdminPersonThreadPage() {
  const { userId = "" } = useParams();
  const [thread, setThread] = useState<PersonThread | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [body, setBody] = useState("");
  const [asksReply, setAsksReply] = useState(false);
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);

  usePageTitle(thread?.personName ? `${thread.personName} · Messages` : "Messages");

  useEffect(() => {
    if (!userId) return;
    let active = true;
    void api.GET("/admin/users/{id}/thread", { params: { path: { id: userId } } }).then(({ data, error }) => {
      if (!active) return;
      if (error || !data) {
        setLoadError("Conversation not found.");
        return;
      }
      setThread(data);
      if (data.messages.some((m) => m.unread)) {
        void api.POST("/admin/users/{id}/thread/read", { params: { path: { id: userId } } }).then(() => actionItemsChanged());
      }
    });
    return () => {
      active = false;
    };
  }, [userId]);

  async function handleSend() {
    setSendError(null);
    setSending(true);
    try {
      const { data, error } = await api.POST("/admin/users/{id}/thread/messages", {
        params: { path: { id: userId } },
        body: { body, asksReply },
      });
      if (error || !data) {
        setSendError((error as { message?: string } | undefined)?.message ?? "Could not send message.");
        return;
      }
      const sent = data as PersonMessage;
      setThread((cur) =>
        cur
          ? {
              ...cur,
              awaitingPerson: asksReply,
              messages: [...cur.messages, sent],
            }
          : cur,
      );
      setBody("");
      setAsksReply(false);
      actionItemsChanged();
    } finally {
      setSending(false);
    }
  }

  const back = { to: "/console/messages", label: "Messages" };

  if (loadError) {
    return (
      <PageShell title="Messages" breadcrumb={{
          parent: { to: "/console/messages", label: "Messages" },
          current: "Conversation",
        }} maxWidth="max-w-3xl">
        <Card className="p-6 text-sm text-slate-500">{loadError}</Card>
      </PageShell>
    );
  }

  if (!thread) {
    return (
      <PageShell title="Messages" breadcrumb={{
          parent: { to: "/console/messages", label: "Messages" },
          current: "Conversation",
          loading: true,
        }} maxWidth="max-w-3xl">
        <p className="text-sm text-slate-400">Loading…</p>
      </PageShell>
    );
  }
  const subtitle = thread.personEmail ? `${thread.personEmail} · Harbormaster Office` : "Harbormaster Office";

  return (
    <PageShell title={thread.personName || "Resident"} subtitle={subtitle} breadcrumb={{
          parent: { to: "/console/messages", label: "Messages" },
          current: thread.personName || "Resident",
        }} maxWidth="max-w-3xl">
      <div className="space-y-4">
        <Card className="divide-y divide-slate-100">
          {thread.messages.length === 0 ? (
            <p className="p-6 text-sm text-slate-500">No messages yet.</p>
          ) : (
            thread.messages.map((m) => (
              <div key={m.id} className="space-y-1 p-4">
                <div className="flex flex-wrap items-baseline justify-between gap-2 text-xs text-slate-500">
                  <span className="font-semibold text-slate-700">
                    {m.authorRole === "person" ? thread.personName || "Resident" : m.authorName || "Staff"}
                  </span>
                  <span>{formatMoment(m.createdAt)}</span>
                </div>
                <div className="text-sm text-slate-800">
                  <Paragraphs text={m.body} />
                </div>
              </div>
            ))
          )}
        </Card>
        <MessageComposer
          groupLabel="Reply to resident"
          recipient={thread.personName || "Resident"}
          about="Harbormaster Office"
          bodyLabel="Message"
          placeholder="Write a reply…"
          body={body}
          onBodyChange={setBody}
          onSend={() => void handleSend()}
          sending={sending}
          disabled={!thread.canSend}
          disabledReason={thread.cannotSendReason}
          askReply={{ checked: asksReply, onChange: setAsksReply, label: "Ask for a reply" }}
          sendLabel="Send message"
          error={sendError}
        />
      </div>
    </PageShell>
  );
}
