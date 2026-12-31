import { useEffect, useId, useRef, useState, type Ref } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { MessageComposer } from "../messages/MessageComposer";
import { personLabel } from "./display";

type AdminUser = components["schemas"]["AdminUser"];
type Channel = components["schemas"]["MessageChannel"];
type DeliveryChannel = "email" | "in_app" | "sms";

const DEFAULT_CHANNELS: DeliveryChannel[] = ["email", "in_app"];
const SMS_LIMIT = 640;

/**
 * PersonComposer embeds the shared MessageComposer on Person Details for one person.
 * It locks the recipient on the server through POST /admin/messages and resets draft
 * state whenever userId changes.
 */
export function PersonComposer({
  user,
  municipalityName,
  canSendPermission,
  messagingEnabled,
  textareaRef,
  onSent,
}: {
  user: AdminUser;
  municipalityName?: string;
  canSendPermission: boolean;
  messagingEnabled: boolean;
  textareaRef?: Ref<HTMLTextAreaElement>;
  onSent?: () => void;
}) {
  const flash = useFlash();
  const headingId = useId();
  const [trackedUserId, setTrackedUserId] = useState(user.id);
  const [body, setBody] = useState("");
  const [chosen, setChosen] = useState<DeliveryChannel[]>(DEFAULT_CHANNELS);
  const [smsAvailable, setSmsAvailable] = useState(false);
  const [channelError, setChannelError] = useState<string | null>(null);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Clear draft text, errors, and channel selections synchronously when userId changes.
  if (trackedUserId !== user.id) {
    setTrackedUserId(user.id);
    setBody("");
    setError(null);
    setChannelError(null);
    setChosen(DEFAULT_CHANNELS);
  }

  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const canQueryChannels =
    messagingEnabled && canSendPermission && user.status === "active" && Boolean(user.email);

  useEffect(() => {
    if (!canQueryChannels) {
      setSmsAvailable(false);
      setChannelError(null);
      return;
    }
    let active = true;
    void api
      .GET("/admin/messages/channels")
      .then(({ data, error: err, response }) => {
        if (!active) return;
        if (!response.ok) {
          setSmsAvailable(false);
          if (response.status === 403) {
            setChannelError(
              serverMessage(err) ?? "You do not have permission to send messages to customers.",
            );
          }
          return;
        }
        setChannelError(null);
        const list = (data as Channel[] | undefined) ?? [];
        const sms = list.find((c) => c.key === "sms");
        setSmsAvailable(Boolean(sms?.available));
      })
      .catch(() => {
        if (active) setSmsAvailable(false);
      });
    return () => {
      active = false;
    };
  }, [canQueryChannels, user.id]);

  const personName = personLabel(user);
  const townLabel = municipalityName?.trim() || "this municipality";
  const subject = (municipalityName?.trim()
    ? `Message from ${municipalityName.trim()}`
    : "Message from the harbormaster"
  ).slice(0, 200);

  let disabledReason: string | null = null;
  if (!messagingEnabled) {
    disabledReason = "Messaging is not enabled for this Authority.";
  } else if (!canSendPermission) {
    disabledReason = "You do not have permission to send messages to customers.";
  } else if (channelError) {
    disabledReason = channelError;
  } else if (user.status !== "active") {
    disabledReason = `This person's account is blocked in ${townLabel}. Unblock first to send messages.`;
  } else if (!user.email) {
    disabledReason = "No email address. Add an email address before sending a message.";
  }

  function toggleChannel(key: DeliveryChannel, checked: boolean) {
    setError(null);
    setChosen((cur) => {
      if (checked) return cur.includes(key) ? cur : [...cur, key];
      return cur.filter((item) => item !== key);
    });
  }

  const smsSelected = smsAvailable && chosen.includes("sms");
  const activeChannels = chosen.filter((c) => c !== "sms" || smsAvailable);
  const smsLength = subject.length + 2 + body.trim().length;

  async function send() {
    if (disabledReason || sending || !body.trim() || activeChannels.length === 0) return;
    setSending(true);
    setError(null);
    try {
      const res = await apiCall(
        () =>
          api.POST("/admin/messages", {
            body: {
              subject,
              body: body.trim(),
              channels: activeChannels,
              audience: { userIds: [user.id] },
            },
          }),
        {
          flash,
          success: `Message sent to ${personName}.`,
          onError: (_status, data) => {
            setError(serverMessage(data) ?? "The message was not sent. Try again.");
            return true;
          },
        },
      );
      if (res.response.ok && mounted.current) {
        setBody("");
        setError(null);
        onSent?.();
      }
    } catch {
      if (mounted.current) {
        setError("The message was not sent. Check your connection and try again.");
      }
    } finally {
      if (mounted.current) setSending(false);
    }
  }

  const note =
    activeChannels.length === 0
      ? "Choose at least one way to send it."
      : smsSelected
        ? `Text: ${smsLength} of ${SMS_LIMIT} characters.`
        : null;

  return (
    <section aria-labelledby={headingId} className="min-w-0 space-y-3">
      <h2 id={headingId} className="text-base font-semibold tracking-tight text-tideline-abyss">
        Message {personName}
      </h2>
      <MessageComposer
        tideline
        textareaRef={textareaRef}
        groupLabel={`Message ${personName}`}
        bodyId={`person-composer-${user.id}`}
        bodyLabel="Message"
        placeholder={`Write a message to ${personName}…`}
        body={body}
        maxLength={10000}
        onBodyChange={(next) => {
          setError(null);
          setBody(next);
        }}
        onSend={() => void send()}
        sendLabel={`Send to ${personName}`}
        sending={sending}
        disabled={sending || !body.trim() || activeChannels.length === 0}
        disabledReason={disabledReason}
        error={error}
        note={note}
        channels={
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-tideline-slate">
            <label className="inline-flex min-h-11 cursor-pointer items-center gap-2 sm:min-h-0">
              <input
                type="checkbox"
                className="h-4 w-4 accent-tideline-magenta"
                checked={chosen.includes("email")}
                disabled={sending}
                onChange={(e) => toggleChannel("email", e.target.checked)}
              />
              <span>Email</span>
            </label>
            <label className="inline-flex min-h-11 cursor-pointer items-center gap-2 sm:min-h-0">
              <input
                type="checkbox"
                className="h-4 w-4 accent-tideline-magenta"
                checked={chosen.includes("in_app")}
                disabled={sending}
                onChange={(e) => toggleChannel("in_app", e.target.checked)}
              />
              <span>In app</span>
            </label>
            <label
              className={`inline-flex min-h-11 items-center gap-2 sm:min-h-0 ${
                smsAvailable ? "cursor-pointer text-tideline-slate" : "cursor-not-allowed text-tideline-muted"
              }`}
            >
              <input
                type="checkbox"
                className="h-4 w-4 accent-tideline-magenta"
                checked={smsSelected}
                disabled={!smsAvailable || sending}
                onChange={(e) => toggleChannel("sms", e.target.checked)}
              />
              <span>{smsAvailable ? "SMS" : "SMS · not set up"}</span>
            </label>
          </div>
        }
      />
    </section>
  );
}
