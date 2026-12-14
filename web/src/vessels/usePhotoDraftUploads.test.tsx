import { useLayoutEffect, useState } from "react";
import { describe, it, expect, vi, afterEach } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import * as draftTransport from "./uploadPhotoDraft";
import { usePhotoDraftUploads } from "./usePhotoDraftUploads";

afterEach(() => vi.restoreAllMocks());

// A photo can be dropped after the component committed and before React ran its passive
// effects (the effects of a render that no discrete event caused run in a later task). A layout
// effect runs in that window. The photo must stay in the list: the setup of the hook must not
// reset a list that already holds an item. The VesselConversation tests failed at random on
// this order, because a drop right after the composer appeared lost its photos.
function Probe({ file }: { file: File }) {
  const uploads = usePhotoDraftUploads("personal", "v1", true);
  useLayoutEffect(() => { uploads.add([file]); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  return <ul aria-label="Photos">{uploads.items.map((item) => <li key={item.id}>{item.file.name}</li>)}</ul>;
}

function LimitProbe() {
  const uploads = usePhotoDraftUploads("personal", "v1", true);
  const [err, setErr] = useState<string | null>(null);
  return <div>
    <button type="button" onClick={() => {
      const files = Array.from({ length: 12 }, (_, i) => new File(["a"], `p-${i}.jpg`, { type: "image/jpeg" }));
      setErr(uploads.add(files));
    }}>Add 12</button>
    <button type="button" onClick={() => {
      const files = Array.from({ length: 38 }, (_, i) => new File(["a"], `m-${i}.jpg`, { type: "image/jpeg" }));
      setErr(uploads.add(files));
    }}>Add 38</button>
    <button type="button" onClick={() => {
      setErr(uploads.add([new File(["a"], "extra.jpg", { type: "image/jpeg" })]));
    }}>Add 51st</button>
    {err && <span role="alert">{err}</span>}
    <ul aria-label="Limit photos">{uploads.items.map((item) => <li key={item.id}>{item.file.name}</li>)}</ul>
  </div>;
}

describe("usePhotoDraftUploads", () => {
  it("keeps a photo added before the passive effects of the first render run", async () => {
    vi.spyOn(draftTransport, "uploadPhotoDraft").mockImplementation(() => new Promise(() => {}));
    render(<Probe file={new File(["a"], "early.jpg", { type: "image/jpeg" })} />);
    await waitFor(() => expect(screen.getByText("early.jpg")).toBeInTheDocument());
    // The list must still hold the photo after every effect has run.
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(screen.getByText("early.jpg")).toBeInTheDocument();
  });

  it("allows attaching more than ten photos up to fifty and rejects the 51st", async () => {
    vi.spyOn(draftTransport, "uploadPhotoDraft").mockImplementation(() => new Promise(() => {}));
    render(<LimitProbe />);
    act(() => { screen.getByRole("button", { name: "Add 12" }).click(); });
    await waitFor(() => expect(screen.getByRole("list", { name: "Limit photos" }).children).toHaveLength(12));
    act(() => { screen.getByRole("button", { name: "Add 38" }).click(); });
    await waitFor(() => expect(screen.getByRole("list", { name: "Limit photos" }).children).toHaveLength(50));
    act(() => { screen.getByRole("button", { name: "Add 51st" }).click(); });
    expect(screen.getByRole("alert")).toHaveTextContent("Attach at most 50 photos to one message.");
    expect(screen.getByRole("list", { name: "Limit photos" }).children).toHaveLength(50);
  });
});
