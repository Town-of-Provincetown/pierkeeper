// Reads a multipart request in an MSW handler. Node's own request.formData() refuses the File
// class that jsdom installs, so a request with a file fails there with an assertion error.
export async function readForm(request: Request): Promise<FormData> {
  const boundary = /boundary=(?:"([^"]+)"|([^;]+))/.exec(request.headers.get("content-type") ?? "");
  if (!boundary) throw new Error("The request is not multipart/form-data.");
  // latin1 keeps one character for each byte, so file contents survive the split.
  const body = new TextDecoder("latin1").decode(await request.arrayBuffer());
  const bytes = (part: string) => Uint8Array.from(part, (c) => c.charCodeAt(0));
  const text = (part: string) => new TextDecoder().decode(bytes(part));
  const form = new FormData();
  for (const part of body.split(`--${boundary[1] ?? boundary[2]}`).slice(1, -1)) {
    const split = part.indexOf("\r\n\r\n");
    const head = text(part.slice(0, split));
    const content = part.slice(split + 4, -2);
    const name = /[; ]name="([^"]*)"/.exec(head)?.[1] ?? "";
    const filename = /filename="([^"]*)"/.exec(head)?.[1];
    if (filename === undefined) form.append(name, text(content));
    else form.append(name, new File([bytes(content)], filename, { type: /content-type: *(\S+)/i.exec(head)?.[1] ?? "" }));
  }
  return form;
}
