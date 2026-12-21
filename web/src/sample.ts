// Parse only files selected by the user. Never send archive metadata, tool
// calls, deleted issues, or non-message records to the embedding service.
export type Document = { Title: string; Text: string };

export function sample(name: string, text: string): Document[] {
  if (/\.(txt|md)$/i.test(name)) return [{ Title: name, Text: text }];
  const rows = text
    .split(/\r?\n/)
    .filter((line) => line.trim())
    .map((line) => JSON.parse(line));
  if (rows[0]?.type !== "header") {
    if (!rows.some((row) => row.kind === "issue"))
      throw Error(
        "Choose Kata JSONL, an AgentsView conversation or a text file.",
      );
    return rows
      .filter((r) => r.kind === "issue" && !r.data.deleted_at)
      .map((r) => ({
        Title: r.data.title,
        Text: [r.data.title, r.data.body].join("\n\n"),
      }));
  }
  const last = rows.at(-1);
  if (
    last?.type !== "trailer" ||
    last.messages !== rows.filter((row) => row.type === "message").length
  )
    throw Error("Incomplete AgentsView session. Export it again.");
  const docs: Document[] = [];
  let previous = "";
  const bytes = new TextEncoder();
  for (let i = 1; i < rows.length - 1; i++) {
    const item = rows[i];
    if (
      item.type !== "message" ||
      item.deleted ||
      !["assistant", "user"].includes(item.role)
    )
      continue;
    let body = "",
      offset = 0;
    while (rows[i + 1]?.type === "text") {
      const part = rows[++i];
      if (
        part.message_id !== item.message_id ||
        part.offset !== offset ||
        typeof part.text !== "string"
      )
        throw Error("Invalid message text in AgentsView export.");
      body += part.text;
      offset += bytes.encode(part.text).length;
    }
    if (offset !== item.text_bytes)
      throw Error("Incomplete message text in AgentsView export.");
    if (!body.trim()) continue;
    if (item.role === "assistant" && previous === item.role)
      docs[docs.length - 1].Text += "\n\n" + body;
    else docs.push({ Title: name, Text: body });
    previous = item.role;
  }
  return docs;
}
