import { useEffect, useState } from "react";
import { Link, useParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { formatMoment } from "../lib/format";
import { PageShell } from "../ui/PageShell";
import { Card } from "../ui/Card";
import { DetailGrid, DetailItem } from "../ui/DetailGrid";
import { CHANNEL_LABEL, deliveryTone, deliveryWords } from "./messageText";
import { deliverySummary } from "./AdminMessages";
import { Paragraphs } from "./Paragraphs";

type Detail = components["schemas"]["BroadcastDetail"];

const TONE = { good: "text-emerald-700", bad: "text-red-700", muted: "text-slate-500" };

// MessageDetail shows a sent message and what happened to it for each person. It reads again
// every few seconds while deliveries are still going out.
export default function MessageDetail() {
  usePageTitle("Message");
  const { id = "" } = useParams();
  const [d, setD] = useState<Detail | null | undefined>(undefined);

  useEffect(() => {
    let live = true;
    let timer: ReturnType<typeof setTimeout>;
    const load = async () => {
      const { data, response } = await api.GET("/admin/messages/{id}", { params: { path: { id } } });
      if (!live) return;
      setD(response.status === 404 ? null : ((data as Detail) ?? null));
      if (data && (data as Detail).pending > 0) timer = setTimeout(() => void load(), 3000);
    };
    void load();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [id]);

  if (d === undefined) return <PageShell title="Message" breadcrumb={{
          parent: { to: "/console/messages", label: "Messages" },
          current: "Message",
          loading: true,
        }}><p className="text-sm text-slate-400">Loading…</p></PageShell>;
  if (d === null) return <PageShell title="Message" breadcrumb={{
          parent: { to: "/console/messages", label: "Messages" },
          current: "Message not found",
        }}><Card className="p-6 text-sm text-slate-500">This message was not found.</Card></PageShell>;

  return (
    <PageShell title={d.subject} breadcrumb={{
          parent: { to: "/console/messages", label: "Messages" },
          current: d.subject,
        }} maxWidth="max-w-4xl">
      <div className="space-y-6">
          <DetailGrid>
            <DetailItem label="Sent">{formatMoment(d.createdAt)}</DetailItem>
            <DetailItem label="By">{d.senderEmail}</DetailItem>
            <DetailItem label="To" sub={d.audienceSummary}>{d.recipientCount} {d.recipientCount === 1 ? "person" : "people"}</DetailItem>
            <DetailItem label="How" sub={deliverySummary(d)}>{d.channels.map((c) => CHANNEL_LABEL[c] ?? c).join(", ")}</DetailItem>
          </DetailGrid>
        <Card className="p-5">
          <Paragraphs text={d.body} />
        </Card>
        <Card>
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <caption className="px-4 pt-3 pb-1 text-left font-semibold text-slate-700">Recipients ({d.recipients.length})</caption>
              <thead>
                <tr className="border-b border-slate-200 text-left text-xs uppercase tracking-wide text-slate-500">
                  <th scope="col" className="px-4 py-2 font-medium">Person</th>
                  {d.channels.map((c) => (
                    <th key={c} scope="col" className="px-4 py-2 font-medium">{CHANNEL_LABEL[c] ?? c}</th>
                  ))}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {d.recipients.map((r) => (
                  <tr key={r.userId}>
                    <td className="px-4 py-2">
                      <Link className="underline" to={`/console/users/${r.userId}`}>{r.name || r.email}</Link>
                      {r.name && <div className="text-xs text-slate-500">{r.email}</div>}
                    </td>
                    {d.channels.map((c) => {
                      const dl = r.deliveries.find((x) => x.channel === c);
                      return (
                        <td key={c} className={`px-4 py-2 ${dl ? TONE[deliveryTone(dl)] : "text-slate-400"}`}>
                          {dl ? deliveryWords(dl, r.readAt) : "—"}
                        </td>
                      );
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      </div>
    </PageShell>
  );
}
