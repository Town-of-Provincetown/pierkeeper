import { useState } from "react";
import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "../test/server";
import { DocumentField, DOCUMENT_UPLOAD_CONCURRENCY, type DocumentConfig } from "./DocumentField";
import { DynamicField } from "./DynamicField";

function makeDeferred() {
  let resolve!: () => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<void>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function parseMultipart(raw: string) {
  return {
    expiryDate: /name="expiryDate"\r\n\r\n([^\r]+)/.exec(raw)?.[1] ?? null,
    contentType: /name="file"; filename="[^"]+"\r\nContent-Type: ([^\r]+)/.exec(raw)?.[1] ?? "",
  };
}

function Harness({
  initialValue,
  config,
  customerUserId,
  onBusyChange,
  onValueChange,
}: {
  initialValue?: unknown;
  config?: DocumentConfig;
  customerUserId?: string;
  onBusyChange?: (busy: boolean) => void;
  onValueChange?: (v: unknown) => void;
}) {
  const [value, setValue] = useState<unknown>(initialValue ?? (config?.multiple ? [] : ""));
  return (
    <div>
      <label htmlFor="doc-test">Documents</label>
      <DocumentField
        idPrefix="doc-test"
        value={value}
        onChange={(next) => {
          setValue(next);
          onValueChange?.(next);
        }}
        config={config}
        customerUserId={customerUserId}
        onBusyChange={onBusyChange}
      />
    </div>
  );
}

describe("DocumentField", () => {
  it("sets multiple on the file input only when config.multiple is true", () => {
    const { rerender } = render(<Harness config={{ multiple: false }} />);
    expect(screen.getByLabelText("Documents")).not.toHaveAttribute("multiple");

    rerender(<Harness config={{ multiple: true }} />);
    expect(screen.getByLabelText("Documents")).toHaveAttribute("multiple");
  });

  it("uploads selected files through a bounded concurrency queue and clears busy only after all settle", async () => {
    const user = userEvent.setup();
    const busyEvents: boolean[] = [];
    let inFlight = 0;
    let maxInFlight = 0;
    const gates = new Map<string, ReturnType<typeof makeDeferred>>();
    const started: string[] = [];

    server.use(
      http.post("*/api/v1/documents", async ({ request }) => {
        const { contentType } = parseMultipart(await request.text());
        const key = contentType.replace("application/x-", "");
        inFlight += 1;
        maxInFlight = Math.max(maxInFlight, inFlight);
        started.push(key);
        const gate = makeDeferred();
        gates.set(key, gate);
        try {
          await gate.promise;
          return HttpResponse.json(
            { id: `doc-${key}`, originalFilename: `${key}.pdf` },
            { status: 201 },
          );
        } finally {
          inFlight -= 1;
        }
      }),
    );

    render(<Harness config={{ multiple: true }} onBusyChange={(b) => busyEvents.push(b)} />);
    const input = screen.getByLabelText("Documents") as HTMLInputElement;

    const names = ["f1", "f2", "f3", "f4", "f5"];
    const files = names.map(
      (name) => new File([name], `${name}.pdf`, { type: `application/x-${name}` }),
    );
    await user.upload(input, files);

    expect(input.value).toBe("");
    expect(input).toBeDisabled();
    expect(screen.getByText("Uploading…")).toBeInTheDocument();
    expect(busyEvents).toEqual([true]);

    await waitFor(() => expect(started).toHaveLength(DOCUMENT_UPLOAD_CONCURRENCY));
    expect(maxInFlight).toBe(DOCUMENT_UPLOAD_CONCURRENCY);

    // Resolve the first wave one by one and confirm busy stays true until the fifth file settles.
    for (const key of [...started]) {
      gates.get(key)?.resolve();
    }
    await waitFor(() => expect(started).toHaveLength(4));
    expect(busyEvents).toEqual([true]);

    for (const key of started.slice(2, 4)) {
      gates.get(key)?.resolve();
    }
    await waitFor(() => expect(started).toHaveLength(5));
    expect(maxInFlight).toBeLessThanOrEqual(DOCUMENT_UPLOAD_CONCURRENCY);
    expect(busyEvents).toEqual([true]);

    gates.get(started[4])?.resolve();
    for (const name of names) {
      await screen.findByRole("link", { name: `${name}.pdf` });
    }

    await waitFor(() => expect(busyEvents).toEqual([true, false]));
    expect(input).toBeEnabled();
    expect(screen.queryByText("Uploading…")).not.toBeInTheDocument();
    expect(screen.getAllByRole("link")).toHaveLength(5);
  });

  it("preserves all document IDs when responses resolve out of order or concurrently", async () => {
    const gates = new Map<string, ReturnType<typeof makeDeferred>>();
    const emitted: unknown[] = [];

    server.use(
      http.post("*/api/v1/documents", async ({ request }) => {
        const { contentType } = parseMultipart(await request.text());
        const key = contentType.replace("application/x-", "");
        const gate = makeDeferred();
        gates.set(key, gate);
        await gate.promise;
        return HttpResponse.json(
          { id: `id-${key}`, originalFilename: `${key}.pdf` },
          { status: 201 },
        );
      }),
    );

    const user = userEvent.setup();
    render(<Harness config={{ multiple: true }} onValueChange={(v) => emitted.push(v)} />);
    const input = screen.getByLabelText("Documents");

    await user.upload(input, [
      new File(["first"], "first.pdf", { type: "application/x-first" }),
      new File(["second"], "second.pdf", { type: "application/x-second" }),
      new File(["third"], "third.pdf", { type: "application/x-third" }),
    ]);

    await waitFor(() => {
      expect(gates.has("first")).toBe(true);
      expect(gates.has("second")).toBe(true);
    });

    // Resolve second before first, then resolve third and first in the same tick.
    gates.get("second")?.resolve();
    await waitFor(() => expect(gates.has("third")).toBe(true));

    gates.get("third")?.resolve();
    gates.get("first")?.resolve();

    await screen.findByRole("link", { name: "first.pdf" });
    await screen.findByRole("link", { name: "second.pdf" });
    await screen.findByRole("link", { name: "third.pdf" });

    const finalValue = emitted[emitted.length - 1] as string[];
    expect(finalValue).toHaveLength(3);
    expect(new Set(finalValue)).toEqual(new Set(["id-second", "id-third", "id-first"]));
  });

  it("preserves valid uploads and shows per-file inline errors on 413, 415, and network errors", async () => {
    const user = userEvent.setup();
    const emitted: unknown[] = [];
    const busyEvents: boolean[] = [];

    server.use(
      http.post("*/api/v1/documents", async ({ request }) => {
        const { contentType } = parseMultipart(await request.text());
        if (contentType === "application/x-huge") return new HttpResponse(null, { status: 413 });
        if (contentType === "application/octet-stream") return new HttpResponse(null, { status: 415 });
        if (contentType === "application/x-drop") return HttpResponse.error();
        const key = contentType.replace("application/x-", "");
        return HttpResponse.json(
          { id: `id-${key}`, originalFilename: `${key}.pdf` },
          { status: 201 },
        );
      }),
    );

    render(
      <Harness
        initialValue={["existing-1"]}
        config={{ multiple: true }}
        onBusyChange={(b) => busyEvents.push(b)}
        onValueChange={(v) => emitted.push(v)}
      />,
    );

    await user.upload(screen.getByLabelText("Documents"), [
      new File(["ok1"], "ok1.pdf", { type: "application/x-ok1" }),
      new File(["huge"], "huge.pdf", { type: "application/x-huge" }),
      new File(["bad"], "bad.exe", { type: "application/octet-stream" }),
      new File(["drop"], "drop.pdf", { type: "application/x-drop" }),
      new File(["ok2"], "ok2.pdf", { type: "application/x-ok2" }),
    ]);

    await screen.findByRole("link", { name: "ok1.pdf" });
    await screen.findByRole("link", { name: "ok2.pdf" });
    await waitFor(() => expect(busyEvents).toEqual([true, false]));

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("huge.pdf: This file is larger than 25 MB.");
    expect(alert).toHaveTextContent("bad.exe: This file type is not accepted.");
    expect(alert).toHaveTextContent("drop.pdf: The document could not be uploaded. Try again.");

    const finalIds = emitted[emitted.length - 1] as string[];
    expect(new Set(finalIds)).toEqual(new Set(["existing-1", "id-ok1", "id-ok2"]));
    expect(screen.getByRole("link", { name: "View document" })).toHaveAttribute(
      "href",
      "/provincetown/api/v1/documents/existing-1",
    );
  });

  it("sends shared expiryDate for every file in a batch and clears it only after the batch finishes", async () => {
    const user = userEvent.setup();
    const gates = new Map<string, ReturnType<typeof makeDeferred>>();
    const receivedExpiry: Record<string, string | null> = {};

    server.use(
      http.post("*/api/v1/documents", async ({ request }) => {
        const { contentType, expiryDate } = parseMultipart(await request.text());
        const key = contentType.replace("application/x-", "");
        receivedExpiry[key] = expiryDate;
        const gate = makeDeferred();
        gates.set(key, gate);
        await gate.promise;
        if (key === "fail") return new HttpResponse(null, { status: 413 });
        return HttpResponse.json(
          { id: `id-${key}`, originalFilename: `${key}.pdf` },
          { status: 201 },
        );
      }),
    );

    render(<Harness config={{ multiple: true, expires: true }} />);
    const expiryInput = screen.getByLabelText("Document expiry date");
    await user.type(expiryInput, "2027-06-01");

    await user.upload(screen.getByLabelText("Documents"), [
      new File(["a"], "a.pdf", { type: "application/x-a" }),
      new File(["fail"], "fail.pdf", { type: "application/x-fail" }),
      new File(["c"], "c.pdf", { type: "application/x-c" }),
    ]);

    await waitFor(() => {
      expect(gates.has("a")).toBe(true);
      expect(gates.has("fail")).toBe(true);
    });

    // After the first two settle, expiry must still be intact while the third file is active.
    gates.get("a")?.resolve();
    await screen.findByRole("link", { name: "a.pdf" });
    expect(expiryInput).toHaveValue("2027-06-01");

    gates.get("fail")?.resolve();
    await waitFor(() => expect(gates.has("c")).toBe(true));
    expect(expiryInput).toHaveValue("2027-06-01");

    gates.get("c")?.resolve();
    await screen.findByRole("link", { name: "c.pdf" });

    await waitFor(() => expect(expiryInput).toHaveValue(""));
    expect(receivedExpiry).toEqual({
      a: "2027-06-01",
      fail: "2027-06-01",
      c: "2027-06-01",
    });
  });

  it("keeps expiryDate when all files fail or when the user changes it mid-batch", async () => {
    const user = userEvent.setup();
    const gate = makeDeferred();
    let mode: "fail" | "ok" = "fail";
    let sentExpiry: string | null = null;

    server.use(
      http.post("*/api/v1/documents", async ({ request }) => {
        sentExpiry = parseMultipart(await request.text()).expiryDate;
        await gate.promise;
        if (mode === "fail") return new HttpResponse(null, { status: 413 });
        return HttpResponse.json({ id: "ok-1", originalFilename: "ok.pdf" }, { status: 201 });
      }),
    );

    render(<Harness config={{ multiple: true, expires: true }} />);
    const expiryInput = screen.getByLabelText("Document expiry date");
    await user.type(expiryInput, "2027-09-01");
    await user.upload(screen.getByLabelText("Documents"), [
      new File(["bad"], "bad.pdf", { type: "application/pdf" }),
    ]);

    gate.resolve();
    expect(await screen.findByRole("alert")).toHaveTextContent("bad.pdf: This file is larger than 25 MB.");
    expect(expiryInput).toHaveValue("2027-09-01");

    // Start a succeeding batch, edit expiry mid-batch, and verify the new date stays after settle.
    const gate2 = makeDeferred();
    mode = "ok";
    server.use(
      http.post("*/api/v1/documents", async ({ request }) => {
        sentExpiry = parseMultipart(await request.text()).expiryDate;
        await gate2.promise;
        return HttpResponse.json({ id: "ok-2", originalFilename: "ok.pdf" }, { status: 201 });
      }),
    );
    await user.upload(screen.getByLabelText("Documents"), [
      new File(["ok"], "ok.pdf", { type: "application/pdf" }),
    ]);
    await user.clear(expiryInput);
    await user.type(expiryInput, "2028-01-15");
    gate2.resolve();
    await screen.findByRole("link", { name: "ok.pdf" });
    expect(sentExpiry).toBe("2027-09-01");
    expect(expiryInput).toHaveValue("2028-01-15");
  });

  it("handles concurrent remove during upload and 409 finalized document refusal", async () => {
    const user = userEvent.setup();
    const gate = makeDeferred();
    const emitted: unknown[] = [];

    server.use(
      http.post("*/api/v1/documents", async () => {
        await gate.promise;
        return HttpResponse.json({ id: "doc-new", originalFilename: "new.pdf" }, { status: 201 });
      }),
      http.delete("*/api/v1/documents/doc-old", () => new HttpResponse(null, { status: 204 })),
      http.delete("*/api/v1/documents/doc-locked", () => new HttpResponse(null, { status: 409 })),
    );

    render(
      <Harness
        initialValue={["doc-old", "doc-locked"]}
        config={{ multiple: true }}
        onValueChange={(v) => emitted.push(v)}
      />,
    );

    await user.upload(screen.getByLabelText("Documents"), [
      new File(["new"], "new.pdf", { type: "application/pdf" }),
    ]);

    const removeButtons = screen.getAllByRole("button", { name: "Remove document" });
    await user.click(removeButtons[0]);
    expect(emitted[emitted.length - 1]).toEqual(["doc-locked"]);

    gate.resolve();
    await screen.findByRole("link", { name: "new.pdf" });
    expect(emitted[emitted.length - 1]).toEqual(["doc-locked", "doc-new"]);

    // Attempting to remove a finalized document shows an inline alert and keeps the ID.
    await user.click(screen.getAllByRole("button", { name: "Remove document" })[0]);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "This document is part of an approved permit and cannot be removed.",
    );
    expect(emitted[emitted.length - 1]).toEqual(["doc-locked", "doc-new"]);
  });

  it("preserves single-file mode replacement, removal, and re-selection of the same file", async () => {
    const user = userEvent.setup();
    const emitted: unknown[] = [];
    let uploadCount = 0;

    server.use(
      http.post("*/api/v1/documents", async () => {
        uploadCount += 1;
        return HttpResponse.json(
          { id: `single-${uploadCount}`, originalFilename: "only.pdf" },
          { status: 201 },
        );
      }),
      http.delete("*/api/v1/documents/:id", () => new HttpResponse(null, { status: 204 })),
    );

    render(<Harness config={{ multiple: false }} onValueChange={(v) => emitted.push(v)} />);
    const input = screen.getByLabelText("Documents");
    const file = new File(["only"], "only.pdf", { type: "application/pdf" });
    const extra = new File(["ignored"], "ignored.pdf", { type: "application/pdf" });

    // Even if multiple files are supplied to the change event, single-file mode sends only one.
    fireEvent.change(input, { target: { files: [file, extra] } });

    await screen.findByRole("link", { name: "only.pdf" });
    expect(uploadCount).toBe(1);
    expect(emitted[emitted.length - 1]).toBe("single-1");
    expect(screen.queryByLabelText("Documents")).not.toBeInTheDocument();

    // Remove and re-select the same file instance.
    await user.click(screen.getByRole("button", { name: "Remove document" }));
    expect(emitted[emitted.length - 1]).toBe("");

    const reInput = await screen.findByLabelText("Documents");
    await user.upload(reInput, file);
    await screen.findByRole("link", { name: "only.pdf" });
    expect(uploadCount).toBe(2);
    expect(emitted[emitted.length - 1]).toBe("single-2");
  });

  it("does not emit stale onBusyChange or onChange updates after unmount", async () => {
    const user = userEvent.setup();
    const gate = makeDeferred();
    const onBusyChange = vi.fn();
    const onValueChange = vi.fn();

    server.use(
      http.post("*/api/v1/documents", async () => {
        await gate.promise;
        return HttpResponse.json({ id: "late-1", originalFilename: "late.pdf" }, { status: 201 });
      }),
    );

    const { unmount } = render(
      <Harness config={{ multiple: true }} onBusyChange={onBusyChange} onValueChange={onValueChange} />,
    );

    await user.upload(screen.getByLabelText("Documents"), [
      new File(["late"], "late.pdf", { type: "application/pdf" }),
      new File(["queued"], "queued.pdf", { type: "application/pdf" }),
    ]);

    await waitFor(() => expect(onBusyChange).toHaveBeenCalledWith(true));
    unmount();

    gate.resolve();
    await Promise.resolve();
    await Promise.resolve();

    expect(onBusyChange).toHaveBeenCalledTimes(1);
    expect(onBusyChange).not.toHaveBeenCalledWith(false);
    expect(onValueChange).not.toHaveBeenCalled();
  });

  it("ignores rapid duplicate onChange events before disabled commits in single-file mode", async () => {
    const gate = makeDeferred();
    let uploadCount = 0;

    server.use(
      http.post("*/api/v1/documents", async () => {
        uploadCount += 1;
        await gate.promise;
        return HttpResponse.json({ id: "single-fast", originalFilename: "first.pdf" }, { status: 201 });
      }),
    );

    render(<Harness config={{ multiple: false }} />);
    const input = screen.getByLabelText("Documents");

    fireEvent.change(input, { target: { files: [new File(["1"], "first.pdf", { type: "application/pdf" })] } });
    fireEvent.change(input, { target: { files: [new File(["2"], "second.pdf", { type: "application/pdf" })] } });

    gate.resolve();
    await screen.findByRole("link", { name: "first.pdf" });
    expect(uploadCount).toBe(1);
  });

  it("explicitly labels the file input in DynamicField so clicking the label does not delete an uploaded document", async () => {
    const user = userEvent.setup();
    let deleted = false;
    server.use(
      http.delete("*/api/v1/documents/:id", () => {
        deleted = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );

    function DynamicHarness() {
      const [val, setVal] = useState<unknown>(["doc-1"]);
      return (
        <DynamicField
          idPrefix="vessel-field"
          field={{
            key: "registration",
            label: "Registration",
            type: "document",
            config: { multiple: true, expires: true },
          }}
          value={val}
          onChange={setVal}
        />
      );
    }

    render(<DynamicHarness />);
    const fileInput = screen.getByLabelText("Registration");
    expect(fileInput).toHaveAttribute("type", "file");
    expect(document.getElementById("vessel-field-registration")).toBe(fileInput);

    await user.click(screen.getByText("Registration"));
    expect(deleted).toBe(false);
    expect(screen.getByRole("link", { name: "View document" })).toHaveAttribute(
      "href",
      "/provincetown/api/v1/documents/doc-1",
    );
  });
});
